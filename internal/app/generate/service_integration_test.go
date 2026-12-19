package generate_test

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/vibewarden/vibewarden/internal/adapters/template"
	"github.com/vibewarden/vibewarden/internal/adapters/yamlmod"
	"github.com/vibewarden/vibewarden/internal/app/generate"
	"github.com/vibewarden/vibewarden/internal/config"
	"github.com/vibewarden/vibewarden/internal/config/templates"
	"github.com/vibewarden/vibewarden/internal/domain/scaffold"
)

// TestGenerate_Integration_ExternalPostgres verifies that the docker-compose
// template omits the local kratos-db container and kratos-migrate init container
// when database.external_url is set, and uses the enriched Kratos DSN (with
// sslmode, connect_timeout, and pool_max_conns appended by BuildDSN).
func TestGenerate_Integration_ExternalPostgres(t *testing.T) {
	renderer := template.NewRenderer(templates.FS)
	svc := generate.NewService(renderer)

	const externalURL = "postgres://user:pass@db.example.com:5432/kratos?sslmode=require"
	// BuildDSN preserves the existing sslmode and appends connect_timeout and
	// pool_max_conns. url.Values.Encode() sorts keys alphabetically.
	const enrichedDSN = "postgres://user:pass@db.example.com:5432/kratos?connect_timeout=10&pool_max_conns=10&sslmode=require"

	tests := []struct {
		name           string
		externalURL    string
		wantSubstrings []string
		wantAbsent     []string
	}{
		{
			name:        "no external_url — local kratos-db included",
			externalURL: "",
			wantSubstrings: []string{
				"kratos-db:",
				"kratos-migrate:",
				"postgres://kratos:${POSTGRES_PASSWORD}@kratos-db:5432/kratos?sslmode=disable",
				"kratos-db-data:",
				"kratos-migrate:\n        condition: service_completed_successfully",
			},
			wantAbsent: []string{
				externalURL,
				enrichedDSN,
			},
		},
		{
			name:        "external_url set — kratos-db and kratos-migrate omitted, DSN enriched",
			externalURL: externalURL,
			wantSubstrings: []string{
				"kratos:",
				enrichedDSN,
			},
			wantAbsent: []string{
				"kratos-db:",
				"kratos-migrate:",
				"kratos-db-data:",
				"postgres://kratos:${POSTGRES_PASSWORD}@kratos-db:5432/kratos?sslmode=disable",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outputDir := t.TempDir()
			cfg := minimalConfig()
			cfg.Database.ExternalURL = tt.externalURL

			if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
				t.Fatalf("Generate() unexpected error: %v", err)
			}

			composePath := filepath.Join(outputDir, "docker-compose.yml")
			data, err := os.ReadFile(composePath)
			if err != nil {
				t.Fatalf("reading docker-compose.yml: %v", err)
			}

			for _, want := range tt.wantSubstrings {
				if !bytes.Contains(data, []byte(want)) {
					t.Errorf("docker-compose.yml missing expected substring %q\n--- content ---\n%s", want, data)
				}
			}
			for _, absent := range tt.wantAbsent {
				if bytes.Contains(data, []byte(absent)) {
					t.Errorf("docker-compose.yml contains unexpected substring %q\n--- content ---\n%s", absent, data)
				}
			}
		})
	}
}

// TestGenerate_Integration_ExternalRedis verifies that the docker-compose
// template omits the local redis container and valkey-data volume when
// rate_limit.redis.url is set to an external Redis URL. When no external URL
// is set the local container is included as before.
func TestGenerate_Integration_ExternalRedis(t *testing.T) {
	renderer := template.NewRenderer(templates.FS)
	svc := generate.NewService(renderer)

	const externalRedisURL = "rediss://user:pass@redis.example.com:6380/1"

	tests := []struct {
		name           string
		redisURL       string
		wantSubstrings []string
		wantAbsent     []string
	}{
		{
			name:     "no external redis url — local redis container included",
			redisURL: "",
			wantSubstrings: []string{
				"redis:",
				"image: valkey/valkey:9-alpine",
				"valkey-data:",
				"VIBEWARDEN_RATE_LIMIT_REDIS_ADDRESS=redis:6379",
				"condition: service_healthy",
			},
			wantAbsent: []string{
				"VIBEWARDEN_RATE_LIMIT_REDIS_URL",
			},
		},
		{
			name:     "external redis url set — local redis container omitted",
			redisURL: externalRedisURL,
			wantSubstrings: []string{
				"VIBEWARDEN_RATE_LIMIT_REDIS_URL=" + externalRedisURL,
			},
			wantAbsent: []string{
				"image: valkey/valkey:9-alpine",
				"valkey-data:",
				"VIBEWARDEN_RATE_LIMIT_REDIS_ADDRESS=redis:6379",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outputDir := t.TempDir()
			cfg := minimalConfig()
			cfg.RateLimit.Store = "redis"
			cfg.RateLimit.Redis.Address = "localhost:6379" // required when URL is empty
			cfg.RateLimit.Redis.URL = tt.redisURL

			if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
				t.Fatalf("Generate() unexpected error: %v", err)
			}

			composePath := filepath.Join(outputDir, "docker-compose.yml")
			data, err := os.ReadFile(composePath)
			if err != nil {
				t.Fatalf("reading docker-compose.yml: %v", err)
			}

			for _, want := range tt.wantSubstrings {
				if !bytes.Contains(data, []byte(want)) {
					t.Errorf("docker-compose.yml missing expected substring %q\n--- content ---\n%s", want, data)
				}
			}
			for _, absent := range tt.wantAbsent {
				if bytes.Contains(data, []byte(absent)) {
					t.Errorf("docker-compose.yml contains unexpected substring %q\n--- content ---\n%s", absent, data)
				}
			}
		})
	}
}

// TestGenerate_Integration_KratosOIDCRendering verifies that the real template
// renderer produces a kratos.yml that includes the OIDC method block when
// social providers are configured and omits it when they are not.
func TestGenerate_Integration_KratosOIDCRendering(t *testing.T) {
	renderer := template.NewRenderer(templates.FS)
	svc := generate.NewService(renderer)

	tests := []struct {
		name           string
		providers      []config.SocialProviderConfig
		wantSubstrings []string
		wantAbsent     []string
	}{
		{
			name:      "no social providers — no OIDC section",
			providers: nil,
			wantAbsent: []string{
				"oidc:",
				"providers:",
			},
		},
		{
			name: "google provider — OIDC section present with google mapper",
			providers: []config.SocialProviderConfig{
				{Provider: "google", ClientID: "my-google-client", ClientSecret: "my-google-secret"},
			},
			wantSubstrings: []string{
				"oidc:",
				"enabled: true",
				"providers:",
				"id: google",
				"provider: google",
				"client_id: my-google-client",
				"client_secret: my-google-secret",
				"mapper_url: file:///etc/kratos/mappers/google.jsonnet",
				"- email",
				"- profile",
			},
		},
		{
			name: "github provider — OIDC section present with github mapper",
			providers: []config.SocialProviderConfig{
				{Provider: "github", ClientID: "ghid", ClientSecret: "ghsecret"},
			},
			wantSubstrings: []string{
				"oidc:",
				"id: github",
				"provider: github",
				"mapper_url: file:///etc/kratos/mappers/github.jsonnet",
				"- user:email",
			},
		},
		{
			name: "generic OIDC provider — uses generic mapper and issuer_url",
			providers: []config.SocialProviderConfig{
				{
					Provider:     "oidc",
					ID:           "acme-sso",
					ClientID:     "oidc-cid",
					ClientSecret: "oidc-secret",
					IssuerURL:    "https://sso.acme.example",
				},
			},
			wantSubstrings: []string{
				"oidc:",
				"id: acme-sso",
				"provider: oidc",
				"mapper_url: file:///etc/kratos/mappers/generic.jsonnet",
				"issuer_url: https://sso.acme.example",
			},
		},
		{
			name: "explicit scopes override provider defaults",
			providers: []config.SocialProviderConfig{
				{
					Provider:     "google",
					ClientID:     "gcid",
					ClientSecret: "gsec",
					Scopes:       []string{"openid", "email"},
				},
			},
			wantSubstrings: []string{
				"- openid",
				"- email",
			},
			wantAbsent: []string{
				"- profile",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outputDir := t.TempDir()
			cfg := minimalConfig()
			cfg.Auth.SocialProviders = tt.providers

			if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
				t.Fatalf("Generate() unexpected error: %v", err)
			}

			kratosYML := filepath.Join(outputDir, "kratos", "kratos.yml")
			data, err := os.ReadFile(kratosYML)
			if err != nil {
				t.Fatalf("reading kratos.yml: %v", err)
			}

			for _, want := range tt.wantSubstrings {
				if !bytes.Contains(data, []byte(want)) {
					t.Errorf("kratos.yml missing expected substring %q\n--- content ---\n%s", want, data)
				}
			}

			for _, absent := range tt.wantAbsent {
				if bytes.Contains(data, []byte(absent)) {
					t.Errorf("kratos.yml contains unexpected substring %q\n--- content ---\n%s", absent, data)
				}
			}
		})
	}
}

// TestGenerate_Integration_KratosBaseURL verifies that the generated
// kratos.yml uses the sidecar's public URL (http[s]://localhost:<port>) as
// serve.public.base_url instead of the internal Docker hostname, because
// browsers need to reach the sidecar, not the internal Kratos container.
//
// Regression test for #977.
func TestGenerate_Integration_KratosBaseURL(t *testing.T) {
	renderer := template.NewRenderer(templates.FS)
	svc := generate.NewService(renderer)

	tests := []struct {
		name        string
		tlsEnabled  bool
		serverPort  int
		wantBaseURL string
		wantAbsent  string
	}{
		{
			name:        "HTTP mode uses http://localhost:<port>",
			tlsEnabled:  false,
			serverPort:  8080,
			wantBaseURL: "base_url: http://localhost:8080",
			wantAbsent:  "base_url: http://127.0.0.1:4433",
		},
		{
			name:        "TLS mode uses https://localhost:<port>",
			tlsEnabled:  true,
			serverPort:  8443,
			wantBaseURL: "base_url: https://localhost:8443",
			wantAbsent:  "base_url: http://127.0.0.1:4433",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outputDir := t.TempDir()
			cfg := minimalConfig()
			cfg.TLS.Enabled = tt.tlsEnabled
			cfg.Server.Port = tt.serverPort

			if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
				t.Fatalf("Generate() unexpected error: %v", err)
			}

			kratosYML := filepath.Join(outputDir, "kratos", "kratos.yml")
			data, err := os.ReadFile(kratosYML)
			if err != nil {
				t.Fatalf("reading kratos.yml: %v", err)
			}

			if !bytes.Contains(data, []byte(tt.wantBaseURL)) {
				t.Errorf("kratos.yml missing expected base_url %q\n--- content ---\n%s", tt.wantBaseURL, data)
			}
			if bytes.Contains(data, []byte(tt.wantAbsent)) {
				t.Errorf("kratos.yml contains unexpected base_url %q\n--- content ---\n%s", tt.wantAbsent, data)
			}
		})
	}
}

// TestGenerate_Integration_KratosUIUrlsUseBuiltInUIPaths verifies that the
// generated kratos.yml points every ui_url at a /_vibewarden/ path the
// sidecar's built-in auth UI actually serves.
//
// Regression test for #977 (redirects must reach the sidecar, not the app)
// and #1516 (the prefix was /auth/, which the built-in UI never served, so
// every Kratos-initiated redirect fell through to the upstream app).
func TestGenerate_Integration_KratosUIUrlsUseBuiltInUIPaths(t *testing.T) {
	renderer := template.NewRenderer(templates.FS)
	svc := generate.NewService(renderer)

	outputDir := t.TempDir()
	cfg := minimalConfig()
	cfg.Server.Port = 8080

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	kratosYML := filepath.Join(outputDir, "kratos", "kratos.yml")
	data, err := os.ReadFile(kratosYML)
	if err != nil {
		t.Fatalf("reading kratos.yml: %v", err)
	}

	wantPaths := []string{
		"ui_url: http://localhost:8080/_vibewarden/settings",
		"ui_url: http://localhost:8080/_vibewarden/recovery",
		"ui_url: http://localhost:8080/_vibewarden/verification",
		"ui_url: http://localhost:8080/_vibewarden/login",
		"ui_url: http://localhost:8080/_vibewarden/registration",
		"default_browser_return_url: http://localhost:8080/_vibewarden/login",
	}

	for _, want := range wantPaths {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("kratos.yml missing expected path %q\n--- content ---\n%s", want, data)
		}
	}

	// No page is served at /_vibewarden/error, so the error flow must land on
	// the login page rather than on a path that falls through to the app.
	if bytes.Contains(data, []byte("/_vibewarden/error")) {
		t.Errorf("kratos.yml references /_vibewarden/error, which the sidecar does not serve\n--- content ---\n%s", data)
	}

	// Ensure the /auth/ paths (never served by the built-in UI) are gone, as
	// are the bare paths they replaced.
	unwantedPaths := []string{
		"ui_url: http://localhost:8080/auth/",
		"default_browser_return_url: http://localhost:8080/auth/",
		"ui_url: http://localhost:8080/login",
		"ui_url: http://localhost:8080/registration",
		"ui_url: http://localhost:8080/recovery",
		"ui_url: http://localhost:8080/verification",
		"ui_url: http://localhost:8080/error\n",
		"ui_url: http://localhost:8080/settings",
	}

	for _, unwanted := range unwantedPaths {
		if bytes.Contains(data, []byte(unwanted)) {
			t.Errorf("kratos.yml contains stale ui_url path %q\n--- content ---\n%s", unwanted, data)
		}
	}
}

// TestGenerate_Integration_KratosUIUrlsCustomMode verifies that auth.ui.mode
// "custom" renders the operator's own URLs into kratos.yml instead of the
// built-in /_vibewarden/ paths, with login_url as the fallback for flows that
// have no URL of their own.
//
// Regression test for #1516.
func TestGenerate_Integration_KratosUIUrlsCustomMode(t *testing.T) {
	renderer := template.NewRenderer(templates.FS)
	svc := generate.NewService(renderer)

	outputDir := t.TempDir()
	cfg := minimalConfig()
	cfg.Server.Port = 8080
	cfg.Auth.UI.Mode = config.AuthUIModeCustom
	cfg.Auth.UI.LoginURL = "https://app.example.com/signin"
	cfg.Auth.UI.RegistrationURL = "/register"

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "kratos", "kratos.yml"))
	if err != nil {
		t.Fatalf("reading kratos.yml: %v", err)
	}

	wantPaths := []string{
		"ui_url: https://app.example.com/signin",
		"ui_url: http://localhost:8080/register",
		"default_browser_return_url: https://app.example.com/signin",
	}
	for _, want := range wantPaths {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("kratos.yml missing expected custom URL %q\n--- content ---\n%s", want, data)
		}
	}

	if bytes.Contains(data, []byte("/_vibewarden/")) {
		t.Errorf("kratos.yml uses built-in UI paths in custom mode\n--- content ---\n%s", data)
	}
}

// TestGenerate_Integration_ComposeBuildContextIsAbsolutePath verifies that the
// generated docker-compose.yml uses an absolute path for the build context
// instead of fragile relative paths like "../../.".
//
// Regression test for #979.
func TestGenerate_Integration_ComposeBuildContextIsAbsolutePath(t *testing.T) {
	renderer := template.NewRenderer(templates.FS)
	svc := generate.NewService(renderer)

	outputDir := t.TempDir()
	cfg := minimalConfig()
	cfg.App.Build = "."

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	composePath := filepath.Join(outputDir, "docker-compose.yml")
	data, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatalf("reading docker-compose.yml: %v", err)
	}

	if bytes.Contains(data, []byte("context: ../../")) {
		t.Error("docker-compose.yml must not use relative '../../' build context")
	}
	if !bytes.Contains(data, []byte("context: /")) {
		t.Error("docker-compose.yml build context should be an absolute path starting with '/'")
	}
}

// TestGenerate_Integration_AddAuthKratosURLsAreComposeServiceNames takes the
// exact vibewarden.yaml `vibew add auth` writes, loads it, generates the stack,
// and requires every sidecar-facing Kratos URL to resolve to a service defined
// in that same docker-compose.yml. The sidecar dials these URLs from inside its
// own container, so a loopback host is unreachable by construction: the bug was
// a 503 from the admin API and a 502 on /self-service/login/browser.
//
// Regression test for #1536.
func TestGenerate_Integration_AddAuthKratosURLsAreComposeServiceNames(t *testing.T) {
	ctx := context.Background()

	projectDir := t.TempDir()
	configPath := filepath.Join(projectDir, "vibewarden.yaml")
	const scaffolded = `server:
  host: "127.0.0.1"
  port: 8080
upstream:
  host: "127.0.0.1"
  port: 3000
tls:
  enabled: false
`
	if err := os.WriteFile(configPath, []byte(scaffolded), 0o644); err != nil {
		t.Fatalf("writing vibewarden.yaml: %v", err)
	}

	if _, err := yamlmod.NewToggler().EnableFeature(ctx, configPath, scaffold.FeatureAuth, scaffold.FeatureOptions{}); err != nil {
		t.Fatalf("vibew add auth: %v", err)
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("loading the config `vibew add auth` produced: %v", err)
	}

	outputDir := t.TempDir()
	svc := generate.NewService(template.NewRenderer(templates.FS))
	if err := svc.Generate(ctx, cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "docker-compose.yml"))
	if err != nil {
		t.Fatalf("reading docker-compose.yml: %v", err)
	}
	var compose struct {
		Services map[string]yaml.Node `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &compose); err != nil {
		t.Fatalf("parsing docker-compose.yml: %v", err)
	}

	urls := []struct {
		key string
		raw string
	}{
		{"kratos.public_url", cfg.Kratos.PublicURL},
		{"kratos.admin_url", cfg.Kratos.AdminURL},
	}
	for _, u := range urls {
		t.Run(u.key, func(t *testing.T) {
			parsed, err := url.Parse(u.raw)
			if err != nil {
				t.Fatalf("%s = %q is not a URL: %v", u.key, u.raw, err)
			}
			if _, ok := compose.Services[parsed.Hostname()]; !ok {
				t.Errorf("%s = %q: host %q is not a service in the generated docker-compose.yml (services: %v)",
					u.key, u.raw, parsed.Hostname(), serviceNames(compose.Services))
			}
		})
	}

	// An absolute login_url would redirect browsers off the sidecar to a
	// Kratos port the generated stack does not publish. The middleware's
	// sidecar-relative default is the only correct value here.
	if cfg.Auth.LoginURL != "" {
		t.Errorf("auth.login_url = %q, want empty so the sidecar-relative default applies", cfg.Auth.LoginURL)
	}
}

// serviceNames returns the sorted service names of a parsed compose file, for
// readable test failures.
func serviceNames(services map[string]yaml.Node) []string {
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
