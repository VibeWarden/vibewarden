package generate_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	templateadapter "github.com/vibewarden/vibewarden/internal/adapters/template"
	"github.com/vibewarden/vibewarden/internal/app/generate"
	"github.com/vibewarden/vibewarden/internal/config"
	configtemplates "github.com/vibewarden/vibewarden/internal/config/templates"
	gendomain "github.com/vibewarden/vibewarden/internal/domain/generate"
)

// realRenderer returns a TemplateRenderer backed by the embedded config templates FS.
// Use this for tests that need to verify actual template output.
func realRenderer() *templateadapter.Renderer {
	return templateadapter.NewRenderer(configtemplates.FS)
}

// fakeRenderer is a minimal ports.TemplateRenderer that records calls and
// writes configurable content to the destination file.
type fakeRenderer struct {
	// renderFn overrides rendering behaviour when set.
	renderFn func(templateName string, data any) ([]byte, error)
}

func (f *fakeRenderer) Render(templateName string, data any) ([]byte, error) {
	if f.renderFn != nil {
		return f.renderFn(templateName, data)
	}
	return []byte("# rendered: " + templateName), nil
}

func (f *fakeRenderer) RenderToFile(templateName string, data any, path string, overwrite bool) error {
	rendered, err := f.Render(templateName, data)
	if err != nil {
		return fmt.Errorf("rendering %q: %w", templateName, err)
	}
	if !overwrite {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("file already exists at %q: %w", path, os.ErrExist)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("checking file %q: %w", path, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating directories: %w", err)
	}
	return os.WriteFile(path, rendered, 0o644)
}

func minimalConfig() *config.Config {
	return &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Kratos: config.KratosConfig{
			PublicURL: "http://localhost:4433",
			AdminURL:  "http://localhost:4434",
			DSN:       "postgres://kratos:secret@localhost:5432/kratos?sslmode=disable",
			SMTP:      config.KratosSMTPConfig{Host: "localhost", Port: 1025, From: "no-reply@vibewarden.local"},
		},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
		},
	}
}

func TestGenerate_CreatesExpectedFiles(t *testing.T) {
	dir := t.TempDir()
	outputDir := filepath.Join(dir, "generated")

	svc := generate.NewService(&fakeRenderer{})
	cfg := minimalConfig()

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	expectedFiles := []string{
		filepath.Join(outputDir, "kratos", "kratos.yml"),
		filepath.Join(outputDir, "kratos", "identity.schema.json"),
		filepath.Join(outputDir, "docker-compose.yml"),
	}

	for _, f := range expectedFiles {
		t.Run(filepath.Base(f), func(t *testing.T) {
			if _, err := os.Stat(f); err != nil {
				t.Errorf("expected file %q to exist: %v", f, err)
			}
		})
	}
}

func TestGenerate_DefaultOutputDir(t *testing.T) {
	// Change working directory to a temp dir so default output dir is clean.
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	tmpDir := t.TempDir()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	svc := generate.NewService(&fakeRenderer{})
	cfg := minimalConfig()

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), ""); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	schemaPath := filepath.Join(tmpDir, ".vibewarden", "generated", "kratos", "identity.schema.json")
	if _, err := os.Stat(schemaPath); err != nil {
		t.Errorf("expected identity.schema.json to exist at default path: %v", err)
	}
}

func TestGenerate_IdentitySchemaPresets(t *testing.T) {
	tests := []struct {
		name           string
		identitySchema string
		wantSubstr     []byte
	}{
		{
			name:           "email_password preset",
			identitySchema: "email_password",
			wantSubstr:     []byte(`"email"`),
		},
		{
			name:           "email_only preset",
			identitySchema: "email_only",
			wantSubstr:     []byte(`"email"`),
		},
		{
			name:           "username_password preset",
			identitySchema: "username_password",
			wantSubstr:     []byte(`"username"`),
		},
		{
			name:           "social preset",
			identitySchema: "social",
			wantSubstr:     []byte(`"picture"`),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			outputDir := filepath.Join(dir, "generated")

			svc := generate.NewService(&fakeRenderer{})
			cfg := minimalConfig()
			cfg.Auth.IdentitySchema = tt.identitySchema

			if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
				t.Fatalf("Generate() unexpected error: %v", err)
			}

			schemaPath := filepath.Join(outputDir, "kratos", "identity.schema.json")
			data, err := os.ReadFile(schemaPath)
			if err != nil {
				t.Fatalf("reading identity.schema.json: %v", err)
			}
			if !bytes.Contains(data, tt.wantSubstr) {
				t.Errorf("identity.schema.json does not contain %q", tt.wantSubstr)
			}
		})
	}
}

func TestGenerate_OverrideIdentitySchema(t *testing.T) {
	customSchema := `{"custom": true}`
	schemaDir := t.TempDir()
	customSchemaPath := filepath.Join(schemaDir, "custom.json")
	if err := os.WriteFile(customSchemaPath, []byte(customSchema), 0600); err != nil {
		t.Fatalf("writing custom schema: %v", err)
	}

	outputDir := t.TempDir()
	svc := generate.NewService(&fakeRenderer{})
	cfg := minimalConfig()
	cfg.Overrides.IdentitySchema = customSchemaPath

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "kratos", "identity.schema.json"))
	if err != nil {
		t.Fatalf("reading identity.schema.json: %v", err)
	}
	if string(data) != customSchema {
		t.Errorf("identity.schema.json = %q, want %q", string(data), customSchema)
	}
}

func TestGenerate_OverrideKratosConfig(t *testing.T) {
	customKratos := "# custom kratos config"
	kratosDir := t.TempDir()
	customKratosPath := filepath.Join(kratosDir, "kratos.yml")
	if err := os.WriteFile(customKratosPath, []byte(customKratos), 0600); err != nil {
		t.Fatalf("writing custom kratos config: %v", err)
	}

	outputDir := t.TempDir()
	svc := generate.NewService(&fakeRenderer{})
	cfg := minimalConfig()
	cfg.Overrides.KratosConfig = customKratosPath

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "kratos", "kratos.yml"))
	if err != nil {
		t.Fatalf("reading kratos.yml: %v", err)
	}
	if string(data) != customKratos {
		t.Errorf("kratos.yml = %q, want %q", string(data), customKratos)
	}
}

func TestGenerate_OverrideComposeFile(t *testing.T) {
	customCompose := "# custom docker-compose config"
	composeDir := t.TempDir()
	customComposePath := filepath.Join(composeDir, "docker-compose.override.yml")
	if err := os.WriteFile(customComposePath, []byte(customCompose), 0600); err != nil {
		t.Fatalf("writing custom compose file: %v", err)
	}

	outputDir := t.TempDir()
	svc := generate.NewService(&fakeRenderer{})
	cfg := minimalConfig()
	cfg.Overrides.ComposeFile = customComposePath

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "docker-compose.yml"))
	if err != nil {
		t.Fatalf("reading docker-compose.yml: %v", err)
	}
	if string(data) != customCompose {
		t.Errorf("docker-compose.yml = %q, want %q", string(data), customCompose)
	}
}

func TestGenerate_RendererError_PropagatesError(t *testing.T) {
	outputDir := t.TempDir()
	svc := generate.NewService(&fakeRenderer{
		renderFn: func(_ string, _ any) ([]byte, error) {
			return nil, fmt.Errorf("render failed")
		},
	})
	cfg := minimalConfig()

	err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir)
	if err == nil {
		t.Error("Generate() expected error when renderer fails, got nil")
	}
}

func TestGenerate_UnknownPreset_ReturnsError(t *testing.T) {
	outputDir := t.TempDir()
	svc := generate.NewService(&fakeRenderer{})
	cfg := minimalConfig()
	cfg.Auth.IdentitySchema = "no_such_preset_or_path_xyz"

	err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir)
	if err == nil {
		t.Error("Generate() expected error for unknown preset, got nil")
	}
}

func TestGenerate_WithSocialProviders_GeneratesMapperFiles(t *testing.T) {
	tests := []struct {
		name          string
		providers     []config.SocialProviderConfig
		wantMappers   []string
		wantNoMappers []string
	}{
		{
			name: "google provider uses google mapper",
			providers: []config.SocialProviderConfig{
				{Provider: "google", ClientID: "gid", ClientSecret: "gsecret"},
			},
			wantMappers:   []string{"google.jsonnet"},
			wantNoMappers: []string{"github.jsonnet"},
		},
		{
			name: "github provider uses github mapper",
			providers: []config.SocialProviderConfig{
				{Provider: "github", ClientID: "ghid", ClientSecret: "ghsecret"},
			},
			wantMappers:   []string{"github.jsonnet"},
			wantNoMappers: []string{"google.jsonnet"},
		},
		{
			name: "generic oidc provider uses generic mapper",
			providers: []config.SocialProviderConfig{
				{Provider: "oidc", ID: "acme", ClientID: "oid", ClientSecret: "osecret", IssuerURL: "https://accounts.acme.example"},
			},
			wantMappers:   []string{"generic.jsonnet"},
			wantNoMappers: []string{"google.jsonnet", "github.jsonnet"},
		},
		{
			name: "multiple providers with overlapping mapper type",
			providers: []config.SocialProviderConfig{
				{Provider: "google", ClientID: "gid", ClientSecret: "gsecret"},
				{Provider: "github", ClientID: "ghid", ClientSecret: "ghsecret"},
				{Provider: "gitlab", ClientID: "glid", ClientSecret: "glsecret"},
			},
			wantMappers:   []string{"google.jsonnet", "github.jsonnet", "generic.jsonnet"},
			wantNoMappers: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outputDir := t.TempDir()
			svc := generate.NewService(&fakeRenderer{})
			cfg := minimalConfig()
			cfg.Auth.SocialProviders = tt.providers

			if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
				t.Fatalf("Generate() unexpected error: %v", err)
			}

			mappersDir := filepath.Join(outputDir, "kratos", "mappers")

			for _, m := range tt.wantMappers {
				path := filepath.Join(mappersDir, m)
				if _, err := os.Stat(path); err != nil {
					t.Errorf("expected mapper file %q to exist: %v", path, err)
				}
			}

			for _, m := range tt.wantNoMappers {
				path := filepath.Join(mappersDir, m)
				if _, err := os.Stat(path); err == nil {
					t.Errorf("unexpected mapper file %q exists", path)
				}
			}
		})
	}
}

func TestGenerate_MapperFilesContainValidJsonnet(t *testing.T) {
	dir := t.TempDir()
	outputDir := filepath.Join(dir, "generated")

	svc := generate.NewService(&fakeRenderer{})
	cfg := minimalConfig()
	cfg.Auth.SocialProviders = []config.SocialProviderConfig{
		{Provider: "google", ClientID: "gid", ClientSecret: "gsecret"},
		{Provider: "github", ClientID: "ghid", ClientSecret: "ghsecret"},
		{Provider: "oidc", ID: "custom", ClientID: "oid", ClientSecret: "osecret", IssuerURL: "https://issuer.example"},
	}

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	mappers := []string{"google.jsonnet", "github.jsonnet", "generic.jsonnet"}
	for _, m := range mappers {
		path := filepath.Join(outputDir, "kratos", "mappers", m)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("reading mapper %q: %v", m, err)
		}
		if !bytes.Contains(data, []byte("identity")) {
			t.Errorf("mapper %q does not contain 'identity' key, content: %s", m, data)
		}
		if !bytes.Contains(data, []byte("traits")) {
			t.Errorf("mapper %q does not contain 'traits' key, content: %s", m, data)
		}
	}
}

func TestGenerate_WithoutSocialProviders_NoMappersDir(t *testing.T) {
	dir := t.TempDir()
	outputDir := filepath.Join(dir, "generated")

	svc := generate.NewService(&fakeRenderer{})
	cfg := minimalConfig()
	// No social providers configured.

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	mappersDir := filepath.Join(outputDir, "kratos", "mappers")
	if _, err := os.Stat(mappersDir); err == nil {
		t.Errorf("expected mappers directory NOT to exist when no social providers configured, but it does: %q", mappersDir)
	}
}

func TestGenerate_SocialProviders_AutoSelectsSocialSchema(t *testing.T) {
	tests := []struct {
		name             string
		identitySchema   string
		socialProviders  []config.SocialProviderConfig
		wantSchemaSubstr []byte
		wantNoSubstr     []byte
	}{
		{
			name:           "auto-upgrades email_password to social when providers configured",
			identitySchema: "email_password",
			socialProviders: []config.SocialProviderConfig{
				{Provider: "google", ClientID: "gid", ClientSecret: "gsecret"},
			},
			wantSchemaSubstr: []byte(`"picture"`),
			wantNoSubstr:     nil,
		},
		{
			name:           "auto-upgrades when identity_schema is empty (uses default)",
			identitySchema: "",
			socialProviders: []config.SocialProviderConfig{
				{Provider: "github", ClientID: "ghid", ClientSecret: "ghsecret"},
			},
			wantSchemaSubstr: []byte(`"picture"`),
			wantNoSubstr:     nil,
		},
		{
			name:           "does not upgrade when explicit non-default schema is set",
			identitySchema: "email_only",
			socialProviders: []config.SocialProviderConfig{
				{Provider: "google", ClientID: "gid", ClientSecret: "gsecret"},
			},
			wantSchemaSubstr: []byte(`"email"`),
			wantNoSubstr:     []byte(`"picture"`),
		},
		{
			name:           "explicit social schema is used as-is",
			identitySchema: "social",
			socialProviders: []config.SocialProviderConfig{
				{Provider: "google", ClientID: "gid", ClientSecret: "gsecret"},
			},
			wantSchemaSubstr: []byte(`"picture"`),
			wantNoSubstr:     nil,
		},
		{
			name:             "no social providers keeps email_password schema",
			identitySchema:   "email_password",
			socialProviders:  nil,
			wantSchemaSubstr: []byte(`"email"`),
			wantNoSubstr:     []byte(`"picture"`),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outputDir := t.TempDir()
			svc := generate.NewService(&fakeRenderer{})
			cfg := minimalConfig()
			cfg.Auth.IdentitySchema = tt.identitySchema
			cfg.Auth.SocialProviders = tt.socialProviders

			if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
				t.Fatalf("Generate() unexpected error: %v", err)
			}

			schemaPath := filepath.Join(outputDir, "kratos", "identity.schema.json")
			data, err := os.ReadFile(schemaPath)
			if err != nil {
				t.Fatalf("reading identity.schema.json: %v", err)
			}
			if !bytes.Contains(data, tt.wantSchemaSubstr) {
				t.Errorf("identity.schema.json does not contain %q; content: %s", tt.wantSchemaSubstr, data)
			}
			if tt.wantNoSubstr != nil && bytes.Contains(data, tt.wantNoSubstr) {
				t.Errorf("identity.schema.json unexpectedly contains %q; content: %s", tt.wantNoSubstr, data)
			}
		})
	}
}

func TestGenerate_WithSocialProviders_KratosTemplatePassesConfig(t *testing.T) {
	dir := t.TempDir()
	outputDir := filepath.Join(dir, "generated")

	var capturedData any
	renderer := &fakeRenderer{
		renderFn: func(templateName string, data any) ([]byte, error) {
			if templateName == "kratos.yml.tmpl" {
				capturedData = data
			}
			return []byte("# rendered: " + templateName), nil
		},
	}

	svc := generate.NewService(renderer)
	cfg := minimalConfig()
	cfg.Auth.SocialProviders = []config.SocialProviderConfig{
		{Provider: "google", ClientID: "my-client-id", ClientSecret: "my-secret"},
	}

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	if capturedData == nil {
		t.Fatal("kratos.yml.tmpl was not rendered")
	}

	renderedCfg, ok := capturedData.(*config.Config)
	if !ok {
		t.Fatalf("expected *config.Config passed to renderer, got %T", capturedData)
	}

	if len(renderedCfg.Auth.SocialProviders) != 1 {
		t.Errorf("expected 1 social provider in rendered config, got %d", len(renderedCfg.Auth.SocialProviders))
	}
	if renderedCfg.Auth.SocialProviders[0].ClientID != "my-client-id" {
		t.Errorf("expected ClientID %q, got %q", "my-client-id", renderedCfg.Auth.SocialProviders[0].ClientID)
	}
}

// appServiceConfig returns a Config with the app section set according to the
// supplied build and image values. The auth section is kept disabled so the
// tests focus on the app service in isolation.
func appServiceConfig(build, image string) *config.Config {
	return &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		App:      config.AppConfig{Build: build, Image: image},
	}
}

// renderCompose runs Generate with the real template renderer and returns the
// contents of the generated docker-compose.yml as a byte slice.
func renderCompose(t *testing.T, cfg *config.Config) []byte {
	t.Helper()
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(outputDir, "docker-compose.yml"))
	if err != nil {
		t.Fatalf("reading docker-compose.yml: %v", err)
	}
	return data
}

func TestGenerate_AppService_BuildMode(t *testing.T) {
	cfg := appServiceConfig(".", "")
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("app:")) {
		t.Error("expected 'app:' service to be present")
	}
	if !bytes.Contains(compose, []byte("build:")) {
		t.Error("expected 'build:' directive")
	}
	// The build context should be an absolute path (ProjectRoot), not a
	// relative "../../." prefix. The absolute path is resolved from cwd at
	// generation time.
	if bytes.Contains(compose, []byte("context: ../../.")) {
		t.Error("build context must be an absolute path, not relative '../../.'")
	}
	if !bytes.Contains(compose, []byte("context: /")) {
		t.Error("expected build context to be an absolute path starting with '/'")
	}
	if bytes.Contains(compose, []byte("image: ${VIBEWARDEN_APP_IMAGE")) {
		t.Error("image: directive must not appear in build mode")
	}
}

func TestGenerate_AppService_ImageMode(t *testing.T) {
	cfg := appServiceConfig("", "ghcr.io/org/myapp:latest")
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("app:")) {
		t.Error("expected 'app:' service to be present")
	}
	if !bytes.Contains(compose, []byte("image: ${VIBEWARDEN_APP_IMAGE:-ghcr.io/org/myapp:latest}")) {
		t.Error("expected image with VIBEWARDEN_APP_IMAGE env var override")
	}
	if bytes.Contains(compose, []byte("build:")) {
		t.Error("build: directive must not appear in image mode")
	}
}

func TestGenerate_AppService_BothSet_BuildTakesPrecedence(t *testing.T) {
	cfg := appServiceConfig("./src", "ghcr.io/org/myapp:latest")
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("build:")) {
		t.Error("expected 'build:' directive when both build and image are set")
	}
	// The build context should be an absolute path (ProjectRoot/src), not a
	// relative "../.././src" prefix.
	if bytes.Contains(compose, []byte("context: ../../")) {
		t.Error("build context must be an absolute path, not relative '../../'")
	}
	if !bytes.Contains(compose, []byte("context: /")) {
		t.Error("expected build context to be an absolute path starting with '/'")
	}
	// The subdirectory "src" must be preserved in the build context path.
	if !bytes.Contains(compose, []byte("/src")) {
		t.Error("build context must include the 'src' subdirectory from App.Build")
	}
	// image: for the app service must not appear when build takes precedence.
	// Note: "image:" still appears in vibewarden service itself so we check
	// for the VIBEWARDEN_APP_IMAGE override pattern specifically.
	if bytes.Contains(compose, []byte("image: ${VIBEWARDEN_APP_IMAGE")) {
		t.Error("image: env-override directive must not appear when build takes precedence")
	}
}

func TestGenerate_AppService_NeitherSet_NoAppService(t *testing.T) {
	cfg := appServiceConfig("", "")
	compose := renderCompose(t, cfg)

	if bytes.Contains(compose, []byte("\n  app:")) {
		t.Error("app service must not be rendered when neither build nor image is set")
	}
}

func TestGenerate_AppService_DependsOn(t *testing.T) {
	tests := []struct {
		name      string
		build     string
		image     string
		wantDepOn bool
	}{
		{"build mode has depends_on app", ".", "", true},
		{"image mode has depends_on app", "", "ghcr.io/org/myapp:latest", true},
		{"no app service has no depends_on app", "", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := appServiceConfig(tt.build, tt.image)
			compose := renderCompose(t, cfg)

			hasDepOn := bytes.Contains(compose, []byte("app:\n        condition: service_healthy"))
			if hasDepOn != tt.wantDepOn {
				t.Errorf("depends_on app present=%v, want %v\ncompose:\n%s", hasDepOn, tt.wantDepOn, compose)
			}
		})
	}
}

func TestGenerate_AppService_UpstreamHost(t *testing.T) {
	tests := []struct {
		name             string
		build            string
		image            string
		wantUpstreamHost string
		wantExtraHosts   bool
	}{
		{
			name:             "build mode uses app container name",
			build:            ".",
			image:            "",
			wantUpstreamHost: "VIBEWARDEN_UPSTREAM_HOST=app",
			wantExtraHosts:   false,
		},
		{
			name:             "image mode uses app container name",
			build:            "",
			image:            "ghcr.io/org/myapp:latest",
			wantUpstreamHost: "VIBEWARDEN_UPSTREAM_HOST=app",
			wantExtraHosts:   false,
		},
		{
			name:             "no app service falls back to host.docker.internal",
			build:            "",
			image:            "",
			wantUpstreamHost: "VIBEWARDEN_UPSTREAM_HOST=host.docker.internal",
			wantExtraHosts:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := appServiceConfig(tt.build, tt.image)
			compose := renderCompose(t, cfg)

			if !bytes.Contains(compose, []byte(tt.wantUpstreamHost)) {
				t.Errorf("expected %q in compose output\ncompose:\n%s", tt.wantUpstreamHost, compose)
			}
			hasExtraHosts := bytes.Contains(compose, []byte("extra_hosts:"))
			if hasExtraHosts != tt.wantExtraHosts {
				t.Errorf("extra_hosts present=%v, want %v", hasExtraHosts, tt.wantExtraHosts)
			}
		})
	}
}

// secretsConfig returns a Config with the secrets section configured as requested.
// store selects the backend: "openbao", "builtin", or "" (empty = builtin).
func secretsConfig(enabled bool, store string, headers []config.SecretsHeaderInjection, env []config.SecretsEnvInjection) *config.Config {
	return &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Secrets: config.SecretsConfig{
			Enabled: enabled,
			Store:   store,
			OpenBao: config.SecretsOpenBaoConfig{
				MountPath: "secret",
			},
			Inject: config.SecretsInjectConfig{
				Headers: headers,
				Env:     env,
			},
		},
	}
}

func TestGenerate_OpenBaoService_SecretEnabled(t *testing.T) {
	cfg := secretsConfig(true, "openbao", nil, nil)
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("openbao:")) {
		t.Error("expected 'openbao:' service when secrets.enabled is true and store is openbao")
	}
	if !bytes.Contains(compose, []byte("quay.io/openbao/openbao:")) {
		t.Error("expected openbao image reference")
	}
	if !bytes.Contains(compose, []byte("BAO_DEV_ROOT_TOKEN_ID:")) {
		t.Error("expected BAO_DEV_ROOT_TOKEN_ID env var")
	}
	if !bytes.Contains(compose, []byte("VIBEWARDEN_SECRETS_OPENBAO_ADDRESS=http://openbao:8200")) {
		t.Error("expected VIBEWARDEN_SECRETS_OPENBAO_ADDRESS env var in vibewarden service")
	}
	if !bytes.Contains(compose, []byte("VIBEWARDEN_SECRETS_OPENBAO_AUTH_TOKEN=")) {
		t.Error("expected VIBEWARDEN_SECRETS_OPENBAO_AUTH_TOKEN env var in vibewarden service")
	}
}

func TestGenerate_OpenBaoService_SecretDisabled(t *testing.T) {
	cfg := secretsConfig(false, "", nil, nil)
	compose := renderCompose(t, cfg)

	if bytes.Contains(compose, []byte("openbao:")) {
		t.Error("openbao service must not be present when secrets.enabled is false")
	}
	if bytes.Contains(compose, []byte("VIBEWARDEN_SECRETS_OPENBAO_ADDRESS")) {
		t.Error("VIBEWARDEN_SECRETS_OPENBAO_ADDRESS must not be present when secrets.enabled is false")
	}
}

func TestGenerate_SeedSecretsService_WithInjectHeaders(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := secretsConfig(true, "openbao", headers, nil)
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("seed-secrets:")) {
		t.Error("expected 'seed-secrets:' service when secrets.enabled, store=openbao, and inject.headers are configured")
	}
	if !bytes.Contains(compose, []byte("seed-secrets.sh")) {
		t.Error("expected seed-secrets.sh volume mount in seed-secrets service")
	}
	if !bytes.Contains(compose, []byte("service_completed_successfully")) {
		t.Error("expected vibewarden depends_on seed-secrets with condition service_completed_successfully")
	}
}

func TestGenerate_SeedSecretsService_WithInjectEnv(t *testing.T) {
	env := []config.SecretsEnvInjection{
		{SecretPath: "app/db-pass", SecretKey: "password", EnvVar: "DB_PASSWORD"},
	}
	cfg := secretsConfig(true, "openbao", nil, env)
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("seed-secrets:")) {
		t.Error("expected 'seed-secrets:' service when secrets.enabled, store=openbao, and inject.env are configured")
	}
	if !bytes.Contains(compose, []byte("service_completed_successfully")) {
		t.Error("expected vibewarden depends_on seed-secrets with condition service_completed_successfully")
	}
}

func TestGenerate_SeedSecretsService_NoInject_NoSeedContainer(t *testing.T) {
	cfg := secretsConfig(true, "openbao", nil, nil)
	compose := renderCompose(t, cfg)

	if bytes.Contains(compose, []byte("seed-secrets:")) {
		t.Error("seed-secrets service must not be present when inject is empty")
	}
	// openbao should be directly depended upon instead
	if !bytes.Contains(compose, []byte("openbao:\n        condition: service_healthy")) {
		t.Errorf("expected vibewarden depends_on openbao with service_healthy when no inject entries\ncompose:\n%s", compose)
	}
}

// openBaoAbsentTokens are strings that must NOT appear in a compose rendered
// without the openbao store selected.
var openBaoAbsentTokens = []string{
	"openbao:",
	"openbao-init:",
	"seed-secrets:",
	"VIBEWARDEN_SECRETS_OPENBAO_ADDRESS",
	"quay.io/openbao/openbao",
	"openbao-data:",
	"openbao-store:",
}

// TestGenerate_BuiltinStore_NoOpenBao asserts that when secrets.enabled is true
// but store is "builtin", no OpenBao infrastructure (service, env vars, volumes)
// is rendered.
func TestGenerate_BuiltinStore_NoOpenBao(t *testing.T) {
	cfg := secretsConfig(true, "builtin", nil, nil)
	compose := renderCompose(t, cfg)

	for _, token := range openBaoAbsentTokens {
		if bytes.Contains(compose, []byte(token)) {
			t.Errorf("builtin store: compose must not contain %q\ncompose:\n%s", token, compose)
		}
	}
}

// TestGenerate_BuiltinStore_EmptyStoreDefaults asserts that an empty Store field
// (which resolves to "builtin") also produces no OpenBao infrastructure.
func TestGenerate_BuiltinStore_EmptyStoreDefaults(t *testing.T) {
	cfg := secretsConfig(true, "", nil, nil)
	compose := renderCompose(t, cfg)

	for _, token := range openBaoAbsentTokens {
		if bytes.Contains(compose, []byte(token)) {
			t.Errorf("empty store (defaults to builtin): compose must not contain %q\ncompose:\n%s", token, compose)
		}
	}
}

// TestGenerate_OpenBaoStore_Present asserts that store:"openbao" renders all
// required OpenBao service blocks, env vars, and (when inject headers are set)
// the seed-secrets service with vibewarden's depends_on referencing it.
func TestGenerate_OpenBaoStore_Present(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := secretsConfig(true, "openbao", headers, nil)
	compose := renderCompose(t, cfg)

	mustContain := []string{
		"openbao:",
		"seed-secrets:",
		"VIBEWARDEN_SECRETS_OPENBAO_ADDRESS",
		"quay.io/openbao/openbao",
	}
	for _, token := range mustContain {
		if !bytes.Contains(compose, []byte(token)) {
			t.Errorf("openbao store: compose must contain %q\ncompose:\n%s", token, compose)
		}
	}
	// vibewarden depends_on seed-secrets when inject headers are set
	if !bytes.Contains(compose, []byte("service_completed_successfully")) {
		t.Error("expected vibewarden depends_on seed-secrets with condition service_completed_successfully")
	}
}

func TestGenerate_RedisService_StoreRedis(t *testing.T) {
	cfg := &config.Config{
		Server:    config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream:  config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		RateLimit: config.RateLimitConfig{Store: "redis"},
	}
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("redis:")) {
		t.Error("expected 'redis:' service when rate_limit.store is redis")
	}
	if !bytes.Contains(compose, []byte("image: valkey/valkey:9-alpine")) {
		t.Error("expected valkey/valkey:9-alpine image")
	}
	if !bytes.Contains(compose, []byte(`command: ["valkey-server", "--appendonly", "yes"]`)) {
		t.Error("expected valkey-server command")
	}
	if !bytes.Contains(compose, []byte(`test: ["CMD", "valkey-cli", "ping"]`)) {
		t.Error("expected valkey-cli healthcheck")
	}
	if !bytes.Contains(compose, []byte("valkey-data:")) {
		t.Error("expected valkey-data volume")
	}
	if bytes.Contains(compose, []byte("redis-data:")) {
		t.Error("redis-data volume must not be reused: Valkey 9 cannot read an RDB written by Redis 7")
	}
	if !bytes.Contains(compose, []byte("VIBEWARDEN_RATE_LIMIT_REDIS_ADDRESS=redis:6379")) {
		t.Error("expected VIBEWARDEN_RATE_LIMIT_REDIS_ADDRESS env var in vibewarden service")
	}
}

func TestGenerate_RedisService_StoreMemory(t *testing.T) {
	cfg := &config.Config{
		Server:    config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream:  config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		RateLimit: config.RateLimitConfig{Store: "memory"},
	}
	compose := renderCompose(t, cfg)

	if bytes.Contains(compose, []byte("\n  redis:")) {
		t.Error("redis service must not be present when rate_limit.store is memory")
	}
	if bytes.Contains(compose, []byte("VIBEWARDEN_RATE_LIMIT_REDIS_ADDRESS")) {
		t.Error("VIBEWARDEN_RATE_LIMIT_REDIS_ADDRESS must not be present when store is memory")
	}
}

func TestGenerate_RedisService_DependsOn(t *testing.T) {
	cfg := &config.Config{
		Server:    config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream:  config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		RateLimit: config.RateLimitConfig{Store: "redis"},
	}
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("redis:\n        condition: service_healthy")) {
		t.Errorf("expected vibewarden depends_on redis with service_healthy\ncompose:\n%s", compose)
	}
}

func TestGenerate_RedisVolume_InVolumesSection(t *testing.T) {
	cfg := &config.Config{
		Server:    config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream:  config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		RateLimit: config.RateLimitConfig{Store: "redis"},
	}
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("volumes:")) {
		t.Error("expected volumes section when redis is enabled")
	}
	if !bytes.Contains(compose, []byte("  valkey-data:")) {
		t.Error("expected valkey-data volume in volumes section")
	}
}

func TestGenerate_SeedSecretsFile_GeneratedWhenNeeded(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := secretsConfig(true, "openbao", headers, nil)

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	seedPath := filepath.Join(outputDir, "seed-secrets.sh")
	info, err := os.Stat(seedPath)
	if err != nil {
		t.Fatalf("expected seed-secrets.sh to exist: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o750 {
		t.Errorf("seed-secrets.sh permissions = %o, want 0750", perm)
	}
	data, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatalf("reading seed-secrets.sh: %v", err)
	}
	if !bytes.Contains(data, []byte("bao kv put")) {
		t.Errorf("seed-secrets.sh does not contain 'bao kv put': %s", data)
	}
	if !bytes.Contains(data, []byte("app/api-key")) {
		t.Errorf("seed-secrets.sh does not contain secret path 'app/api-key': %s", data)
	}
}

func TestGenerate_SeedSecretsFile_NotGeneratedWhenNotNeeded(t *testing.T) {
	cfg := secretsConfig(true, "openbao", nil, nil)

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	seedPath := filepath.Join(outputDir, "seed-secrets.sh")
	if _, err := os.Stat(seedPath); err == nil {
		t.Error("seed-secrets.sh must not be generated when no inject entries are configured")
	}
}

func TestGenerate_SeedSecretsFile_NotGeneratedWhenSecretsDisabled(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := secretsConfig(false, "", headers, nil)

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	seedPath := filepath.Join(outputDir, "seed-secrets.sh")
	if _, err := os.Stat(seedPath); err == nil {
		t.Error("seed-secrets.sh must not be generated when secrets.enabled is false")
	}
}

func TestGenerate_SeedSecretsFile_ContainsBothHeadersAndEnv(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "api_key", Header: "X-API-Key"},
	}
	env := []config.SecretsEnvInjection{
		{SecretPath: "app/db-pass", SecretKey: "password", EnvVar: "DB_PASSWORD"},
	}
	cfg := secretsConfig(true, "openbao", headers, env)

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	seedPath := filepath.Join(outputDir, "seed-secrets.sh")
	data, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatalf("reading seed-secrets.sh: %v", err)
	}
	if !bytes.Contains(data, []byte("app/api-key")) {
		t.Errorf("seed-secrets.sh missing header secret path: %s", data)
	}
	if !bytes.Contains(data, []byte("X-API-Key")) {
		t.Errorf("seed-secrets.sh missing header name: %s", data)
	}
	if !bytes.Contains(data, []byte("app/db-pass")) {
		t.Errorf("seed-secrets.sh missing env secret path: %s", data)
	}
	if !bytes.Contains(data, []byte("DB_PASSWORD")) {
		t.Errorf("seed-secrets.sh missing env var name: %s", data)
	}
}

// TestGenerate_BuiltinStore_NoOrphanOnDiskFiles asserts that when
// secrets.enabled is true but store is "builtin", the two OpenBao-only on-disk
// artifacts (openbao/config.hcl and seed-secrets.sh) are NOT written to the
// output directory even when all other conditions that previously triggered
// them (prod profile, inject entries) are satisfied. With store:builtin there
// is no OpenBao service in compose, so these files would be dangling artifacts.
func TestGenerate_BuiltinStore_NoOrphanOnDiskFiles(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	env := []config.SecretsEnvInjection{
		{SecretPath: "app/db-pass", SecretKey: "password", EnvVar: "DB_PASSWORD"},
	}
	// prod profile + inject entries + enabled:true — all conditions that
	// triggered the old Secrets.Enabled guards. Store is "builtin".
	cfg := secretsConfig(true, "builtin", headers, env)
	cfg.Profile = "prod"

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	if _, err := os.Stat(filepath.Join(outputDir, "openbao", "config.hcl")); err == nil {
		t.Error("openbao/config.hcl must NOT be written when store is builtin (no OpenBao service to consume it)")
	}
	if _, err := os.Stat(filepath.Join(outputDir, "seed-secrets.sh")); err == nil {
		t.Error("seed-secrets.sh must NOT be written when store is builtin (seed-secrets container is not emitted)")
	}
}

// TestGenerate_OpenBaoStore_OnDiskFilesWritten asserts that with store:"openbao",
// prod profile, and inject entries the two OpenBao on-disk files ARE written.
func TestGenerate_OpenBaoStore_OnDiskFilesWritten(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	env := []config.SecretsEnvInjection{
		{SecretPath: "app/db-pass", SecretKey: "password", EnvVar: "DB_PASSWORD"},
	}
	cfg := secretsConfig(true, "openbao", headers, env)
	cfg.Profile = "prod"

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	for _, name := range []string{"config.hcl", "migrate.hcl", "init.sh"} {
		if _, err := os.Stat(filepath.Join(outputDir, "openbao", name)); err != nil {
			t.Errorf("openbao/%s must be written when store is openbao and profile is prod: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outputDir, "seed-secrets.sh")); err != nil {
		t.Errorf("seed-secrets.sh must be written when store is openbao and inject entries are configured: %v", err)
	}
}

// observabilityConfig returns a Config with observability enabled and the
// given custom values. Zero values fall back to the supplied defaults.
func observabilityConfig(grafanaPort, prometheusPort, lokiPort, retentionDays int) *config.Config {
	return &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Observability: config.ObservabilityConfig{
			Enabled:        true,
			GrafanaPort:    grafanaPort,
			PrometheusPort: prometheusPort,
			LokiPort:       lokiPort,
			RetentionDays:  retentionDays,
		},
	}
}

func TestGenerate_Observability_WhenEnabled(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	expectedFiles := []string{
		filepath.Join(outputDir, "observability", "prometheus", "prometheus.yml"),
		filepath.Join(outputDir, "observability", "grafana", "provisioning", "datasources", "datasources.yml"),
		filepath.Join(outputDir, "observability", "grafana", "provisioning", "dashboards", "dashboards.yml"),
		filepath.Join(outputDir, "observability", "grafana", "dashboards", "vibewarden.json"),
		filepath.Join(outputDir, "observability", "loki", "loki-config.yml"),
		filepath.Join(outputDir, "observability", "promtail", "promtail-config.yml"),
		filepath.Join(outputDir, "observability", "otel-collector", "config.yaml"),
	}

	for _, f := range expectedFiles {
		t.Run(filepath.Base(f), func(t *testing.T) {
			if _, err := os.Stat(f); err != nil {
				t.Errorf("expected file %q to exist: %v", f, err)
			}
		})
	}
}

func TestGenerate_Observability_WhenDisabled(t *testing.T) {
	// Obs config files must always be written regardless of Observability.Enabled.
	// The files are inert until the obs compose profile is activated. Without them
	// Docker auto-creates bind-mount sources as empty directories, causing mount
	// type mismatches. See fix(#1184).
	cfg := &config.Config{
		Server:        config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream:      config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Observability: config.ObservabilityConfig{Enabled: false},
	}
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	obsDir := filepath.Join(outputDir, "observability")
	if _, err := os.Stat(obsDir); err != nil {
		t.Errorf("observability directory must be created even when observability is disabled: %v", err)
	}
}

func TestGenerate_Observability_PrometheusConfig(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "observability", "prometheus", "prometheus.yml"))
	if err != nil {
		t.Fatalf("reading prometheus.yml: %v", err)
	}

	// Prometheus now scrapes the OTel Collector's Prometheus exporter, not VibeWarden directly.
	if !bytes.Contains(data, []byte("otel-collector:8889")) {
		t.Errorf("prometheus.yml should target otel-collector:8889, content:\n%s", data)
	}
	if !bytes.Contains(data, []byte("job_name: 'otel-collector'")) {
		t.Errorf("prometheus.yml should have job_name 'otel-collector', content:\n%s", data)
	}
	if bytes.Contains(data, []byte("/_vibewarden/metrics")) {
		t.Errorf("prometheus.yml must not scrape /_vibewarden/metrics directly when observability is enabled, content:\n%s", data)
	}
}

func TestGenerate_Observability_LokiRetention(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 14)
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "observability", "loki", "loki-config.yml"))
	if err != nil {
		t.Fatalf("reading loki-config.yml: %v", err)
	}

	// 14 days * 24 hours = 336h
	if !bytes.Contains(data, []byte("336h")) {
		t.Errorf("loki-config.yml should have retention_period: 336h for 14 days, content:\n%s", data)
	}
}

func TestGenerate_Observability_GrafanaDatasources(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "observability", "grafana", "provisioning", "datasources", "datasources.yml"))
	if err != nil {
		t.Fatalf("reading datasources.yml: %v", err)
	}

	if !bytes.Contains(data, []byte("http://prometheus:9090")) {
		t.Errorf("datasources.yml should reference http://prometheus:9090, content:\n%s", data)
	}
	if !bytes.Contains(data, []byte("http://loki:3100")) {
		t.Errorf("datasources.yml should reference http://loki:3100, content:\n%s", data)
	}
	if !bytes.Contains(data, []byte("http://jaeger:16686")) {
		t.Errorf("datasources.yml should reference http://jaeger:16686, content:\n%s", data)
	}
}

func TestGenerate_Observability_Dashboard(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "observability", "grafana", "dashboards", "vibewarden.json"))
	if err != nil {
		t.Fatalf("reading vibewarden.json: %v", err)
	}

	// Verify it is valid JSON.
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		t.Errorf("vibewarden.json should be a JSON object, got: %q...", data[:min(50, len(data))])
	}
	if len(data) == 0 {
		t.Error("vibewarden.json should not be empty")
	}
}

func TestGenerate_Observability_ComposeServices(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	compose := renderCompose(t, cfg)

	for _, svc := range []string{"prometheus:", "loki:", "promtail:", "otel-collector:", "jaeger:", "grafana:"} {
		if !bytes.Contains(compose, []byte(svc)) {
			t.Errorf("expected service %q in compose output when observability enabled", svc)
		}
	}
}

func TestGenerate_Observability_ComposeProfiles(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	compose := renderCompose(t, cfg)

	// All six observability services should carry the observability profile.
	count := bytes.Count(compose, []byte("- observability"))
	if count < 6 {
		t.Errorf("expected at least 6 occurrences of '- observability' profile annotation, got %d\ncompose:\n%s", count, compose)
	}
}

func TestGenerate_Observability_ComposeVolumes(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	compose := renderCompose(t, cfg)

	for _, vol := range []string{"prometheus-data:", "loki-data:", "grafana-data:"} {
		if !bytes.Contains(compose, []byte(vol)) {
			t.Errorf("expected volume %q in compose volumes section, content:\n%s", vol, compose)
		}
	}
}

func TestGenerate_Observability_ComposePorts(t *testing.T) {
	cfg := observabilityConfig(3001, 9091, 3101, 7)
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte(`"9091:9090"`)) {
		t.Errorf("expected prometheus port mapping 9091:9090\ncompose:\n%s", compose)
	}
	if !bytes.Contains(compose, []byte(`"3101:3100"`)) {
		t.Errorf("expected loki port mapping 3101:3100\ncompose:\n%s", compose)
	}
	if !bytes.Contains(compose, []byte(`"3001:3000"`)) {
		t.Errorf("expected grafana port mapping 3001:3000\ncompose:\n%s", compose)
	}
}

func TestGenerate_Observability_ComposeDependsOn(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	compose := renderCompose(t, cfg)

	// Promtail depends on loki having started. It cannot wait for healthy:
	// grafana/loki is distroless from 3.7.0 on (only /usr/bin/loki, no shell
	// or wget), so the container carries no healthcheck at all (#1495).
	if !bytes.Contains(compose, []byte("loki:\n        condition: service_started")) {
		t.Errorf("expected promtail depends_on loki with service_started\ncompose:\n%s", compose)
	}
	if bytes.Contains(compose, []byte("loki:\n        condition: service_healthy")) {
		t.Errorf("no service may wait on loki being healthy — the distroless image has no healthcheck\ncompose:\n%s", compose)
	}
	// Grafana depends on prometheus and loki being healthy.
	if !bytes.Contains(compose, []byte("prometheus:\n        condition: service_healthy")) {
		t.Errorf("expected grafana depends_on prometheus with service_healthy\ncompose:\n%s", compose)
	}
}

func TestGenerate_Observability_AlwaysPresent_WithProfile(t *testing.T) {
	// Obs services are always emitted in the compose file, even when
	// cfg.Observability.Enabled is false. They are inert until the
	// observability profile is activated via `vibew obs up` (obs services
	// emitted unconditionally, fixes #1176/#1177).
	cfg := &config.Config{
		Server:        config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream:      config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Observability: config.ObservabilityConfig{Enabled: false},
	}
	compose := renderCompose(t, cfg)

	// All obs services must be present with profiles: [observability].
	for _, svc := range []string{"prometheus:", "grafana:", "loki:", "promtail:", "otel-collector:", "jaeger:"} {
		if !bytes.Contains(compose, []byte(svc)) {
			t.Errorf("service %q must always appear in compose (gated by profiles: [observability], not by cfg flag)\ncompose:\n%s", svc, compose)
		}
	}
	// Obs volumes must be present unconditionally.
	for _, vol := range []string{"prometheus-data:", "loki-data:", "grafana-data:"} {
		if !bytes.Contains(compose, []byte(vol)) {
			t.Errorf("volume %q must always appear in compose\ncompose:\n%s", vol, compose)
		}
	}
	// OTLP env vars MUST NOT appear when observability is disabled — they are
	// still gated by cfg.Observability.Enabled. Making them unconditional
	// would cause the sidecar to attempt OTLP push to an absent collector.
	for _, env := range []string{"VIBEWARDEN_TELEMETRY_OTLP_ENABLED", "VIBEWARDEN_TELEMETRY_OTLP_ENDPOINT"} {
		if bytes.Contains(compose, []byte(env)) {
			t.Errorf("OTLP env var %q must not appear when observability is disabled\ncompose:\n%s", env, compose)
		}
	}
	// Profile annotation must be present to keep the services inert.
	count := bytes.Count(compose, []byte("- observability"))
	if count < 6 {
		t.Errorf("expected at least 6 profile annotations for obs services, got %d", count)
	}
}

// --- OTel Collector tests ---

func TestGenerate_OtelCollector_ConfigFileCreated(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	configPath := filepath.Join(outputDir, "observability", "otel-collector", "config.yaml")
	if _, err := os.Stat(configPath); err != nil {
		t.Errorf("expected otel-collector config.yaml to exist at %q: %v", configPath, err)
	}
}

func TestGenerate_OtelCollector_ConfigContainsReceivers(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "observability", "otel-collector", "config.yaml"))
	if err != nil {
		t.Fatalf("reading otel-collector config.yaml: %v", err)
	}

	checks := []struct {
		desc    string
		contain []byte
	}{
		{"OTLP receiver", []byte("otlp:")},
		{"OTLP HTTP endpoint", []byte("0.0.0.0:4318")},
		{"Prometheus exporter endpoint", []byte("0.0.0.0:8889")},
		{"Loki OTLP exporter endpoint", []byte("http://loki:3100/otlp")},
		{"metrics pipeline", []byte("metrics:")},
		{"logs pipeline", []byte("logs:")},
		{"queue_batch processor", []byte("queue_batch:")},
	}

	for _, c := range checks {
		if !bytes.Contains(data, c.contain) {
			t.Errorf("otel-collector config.yaml missing %s (%q), content:\n%s", c.desc, c.contain, data)
		}
	}
}

func TestGenerate_OtelCollector_ComposeService(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("otel/opentelemetry-collector-contrib:")) {
		t.Errorf("expected otel-collector-contrib image in compose output\ncompose:\n%s", compose)
	}
	if !bytes.Contains(compose, []byte("otel-collector/config.yaml:/etc/otelcol-contrib/config.yaml")) {
		t.Errorf("expected otel-collector config volume mount\ncompose:\n%s", compose)
	}
	// No healthcheck test — otel-collector-contrib uses a distroless image.
}

func TestGenerate_OtelCollector_ComposeDependsOn(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	compose := renderCompose(t, cfg)

	// otel-collector depends on loki being healthy.
	// grafana depends on otel-collector being healthy.
	if !bytes.Contains(compose, []byte("otel-collector:\n        condition: service_started")) {
		t.Errorf("expected grafana depends_on otel-collector with service_healthy\ncompose:\n%s", compose)
	}
}

func TestGenerate_OtelCollector_OtlpEnvVars(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("VIBEWARDEN_TELEMETRY_OTLP_ENABLED=true")) {
		t.Errorf("expected VIBEWARDEN_TELEMETRY_OTLP_ENABLED=true in compose when observability enabled\ncompose:\n%s", compose)
	}
	if !bytes.Contains(compose, []byte("VIBEWARDEN_TELEMETRY_OTLP_ENDPOINT=http://otel-collector:4318")) {
		t.Errorf("expected VIBEWARDEN_TELEMETRY_OTLP_ENDPOINT env var pointing to collector\ncompose:\n%s", compose)
	}
	if !bytes.Contains(compose, []byte("VIBEWARDEN_TELEMETRY_LOGS_OTLP=true")) {
		t.Errorf("expected VIBEWARDEN_TELEMETRY_LOGS_OTLP=true in compose when observability enabled\ncompose:\n%s", compose)
	}
}

func TestGenerate_OtelCollector_OtlpEnvVars_AbsentWhenDisabled(t *testing.T) {
	cfg := &config.Config{
		Server:        config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream:      config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Observability: config.ObservabilityConfig{Enabled: false},
	}
	compose := renderCompose(t, cfg)

	if bytes.Contains(compose, []byte("VIBEWARDEN_TELEMETRY_OTLP_ENABLED")) {
		t.Errorf("VIBEWARDEN_TELEMETRY_OTLP_ENABLED must not appear when observability is disabled\ncompose:\n%s", compose)
	}
	if bytes.Contains(compose, []byte("VIBEWARDEN_TELEMETRY_OTLP_ENDPOINT")) {
		t.Errorf("VIBEWARDEN_TELEMETRY_OTLP_ENDPOINT must not appear when observability is disabled\ncompose:\n%s", compose)
	}
	if bytes.Contains(compose, []byte("VIBEWARDEN_TELEMETRY_LOGS_OTLP")) {
		t.Errorf("VIBEWARDEN_TELEMETRY_LOGS_OTLP must not appear when observability is disabled\ncompose:\n%s", compose)
	}
}

func TestGenerate_OtelCollector_PresentEvenWhenDisabled(t *testing.T) {
	// otel-collector config must be written even when Observability.Enabled is false.
	// Symmetric with the compose-template gate removal in PR #1182. See fix(#1184).
	cfg := &config.Config{
		Server:        config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream:      config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Observability: config.ObservabilityConfig{Enabled: false},
	}
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	configPath := filepath.Join(outputDir, "observability", "otel-collector", "config.yaml")
	info, err := os.Stat(configPath)
	if err != nil {
		t.Errorf("otel-collector config.yaml must exist even when observability is disabled: %v", err)
		return
	}
	if !info.Mode().IsRegular() {
		t.Errorf("otel-collector config.yaml must be a regular file, got mode %v", info.Mode())
	}
}

// TestGenerate_Observability_FilesAreRegular_WhenDisabled is the regression
// test for fix(#1184): when Observability.Enabled is false, all seven obs config
// file paths must exist as regular, non-empty files. Prior to the fix the
// generator skipped writing these files and Docker auto-created the bind-mount
// sources as empty directories, causing mount-type mismatch errors at container
// start.
func TestGenerate_Observability_FilesAreRegular_WhenDisabled(t *testing.T) {
	cfg := &config.Config{
		Server:        config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream:      config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Observability: config.ObservabilityConfig{Enabled: false},
	}
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	obsDir := filepath.Join(outputDir, "observability")
	paths := []struct {
		name string
		rel  string
	}{
		{"prometheus.yml", filepath.Join("prometheus", "prometheus.yml")},
		{"grafana datasources.yml", filepath.Join("grafana", "provisioning", "datasources", "datasources.yml")},
		{"grafana dashboards.yml", filepath.Join("grafana", "provisioning", "dashboards", "dashboards.yml")},
		{"grafana vibewarden.json", filepath.Join("grafana", "dashboards", "vibewarden.json")},
		{"loki-config.yml", filepath.Join("loki", "loki-config.yml")},
		{"promtail-config.yml", filepath.Join("promtail", "promtail-config.yml")},
		{"otel-collector config.yaml", filepath.Join("otel-collector", "config.yaml")},
	}

	for _, p := range paths {
		p := p
		t.Run(p.name, func(t *testing.T) {
			full := filepath.Join(obsDir, p.rel)
			info, err := os.Stat(full)
			if err != nil {
				t.Errorf("expected %q to exist: %v", full, err)
				return
			}
			if !info.Mode().IsRegular() {
				t.Errorf("%q must be a regular file (not a directory), got mode %v", full, info.Mode())
			}
			if info.Size() == 0 {
				t.Errorf("%q must be non-empty", full)
			}
		})
	}
}

// --- Jaeger tests ---

func TestGenerate_Jaeger_ComposeService(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("jaegertracing/jaeger:")) {
		t.Errorf("expected jaegertracing/jaeger image in compose output\ncompose:\n%s", compose)
	}
	if !bytes.Contains(compose, []byte("16686:16686")) {
		t.Errorf("expected Jaeger UI port 16686 exposed\ncompose:\n%s", compose)
	}
}

func TestGenerate_Jaeger_ComposeDependsOn(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	compose := renderCompose(t, cfg)

	// otel-collector depends on jaeger being healthy.
	if !bytes.Contains(compose, []byte("jaeger:\n        condition: service_healthy")) {
		t.Errorf("expected otel-collector and grafana depends_on jaeger with service_healthy\ncompose:\n%s", compose)
	}
}

func TestGenerate_Jaeger_OtelCollector_TracesPipeline(t *testing.T) {
	cfg := observabilityConfig(3001, 9090, 3100, 7)
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "observability", "otel-collector", "config.yaml"))
	if err != nil {
		t.Fatalf("reading otel-collector config.yaml: %v", err)
	}

	checks := []struct {
		desc    string
		contain []byte
	}{
		{"Jaeger exporter section", []byte("otlp_grpc/jaeger:")},
		{"Jaeger endpoint", []byte("jaeger:4317")},
		{"traces pipeline", []byte("traces:")},
		{"traces receivers", []byte("[otlp]")},
		{"traces exporters referencing jaeger", []byte("[otlp_grpc/jaeger]")},
	}

	for _, c := range checks {
		t.Run(c.desc, func(t *testing.T) {
			if !bytes.Contains(data, c.contain) {
				t.Errorf("otel-collector config.yaml missing %s (%q), content:\n%s", c.desc, c.contain, data)
			}
		})
	}
}

func TestGenerate_Jaeger_AlwaysPresent_WithObsProfile(t *testing.T) {
	// jaeger is always present in the compose file — it is part of the
	// observability profile and is inert until `vibew obs up` is run.
	// Obs services are emitted unconditionally, gated by profile (fixes #1176/#1177).
	cfg := &config.Config{} // observability not enabled in config
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("jaeger:")) {
		t.Error("jaeger service must always be present in compose (gated by profiles: [observability])")
	}
	// The profile annotation must be present to keep it inert.
	if !bytes.Contains(compose, []byte("- observability")) {
		t.Error("compose must include profiles: [observability] annotation on obs services")
	}
}

// TestGenerate_Tempo_NotPresent_WhenDisabled is replaced by TestGenerate_Jaeger_AlwaysPresent_WithObsProfile above.

// --- Credential generation tests ---

// fakeCredentialGenerator is a test double for ports.CredentialGenerator.
type fakeCredentialGenerator struct {
	creds *gendomain.GeneratedCredentials
	err   error
}

func (f *fakeCredentialGenerator) Generate(_ context.Context) (*gendomain.GeneratedCredentials, error) {
	return f.creds, f.err
}

// fakeCredentialStore is a test double for ports.CredentialStore.
type fakeCredentialStore struct {
	written  *gendomain.GeneratedCredentials
	writeErr error
}

func (f *fakeCredentialStore) Write(_ context.Context, creds *gendomain.GeneratedCredentials, _ string) error {
	f.written = creds
	return f.writeErr
}

func (f *fakeCredentialStore) Read(_ context.Context, _ string) (*gendomain.GeneratedCredentials, error) {
	return f.written, nil
}

// fixedCreds returns a deterministic GeneratedCredentials for testing.
func fixedCreds() *gendomain.GeneratedCredentials {
	return &gendomain.GeneratedCredentials{
		PostgresPassword:     "fixed_postgres_pass_32chars_abcd",
		KratosCookieSecret:   "fixed_cookie_secret_32chars_abcd",
		KratosCipherSecret:   "fixed_cipher_secret_32chars_abcd",
		GrafanaAdminPassword: "fixed_grafana_pass24ab",
		OpenBaoProdToken:     "fixed_openbao_token_32chars_abcd",
	}
}

func TestGenerate_ProdProfile_SecretsDisabled_Succeeds(t *testing.T) {
	// Secrets are no longer mandatory for the prod profile; generation must
	// succeed so that operators who manage secrets externally are not blocked.
	outputDir := t.TempDir()
	svc := generate.NewServiceWithCredentials(
		&fakeRenderer{},
		&fakeCredentialGenerator{creds: fixedCreds()},
		&fakeCredentialStore{},
	)
	cfg := minimalConfig()
	cfg.Profile = "prod"
	cfg.Secrets.Enabled = false

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Errorf("Generate() unexpected error for prod profile without secrets.enabled: %v", err)
	}
}

func TestGenerate_ProdProfile_SecretsDisabled_OpenBaoAbsent(t *testing.T) {
	// When secrets.enabled is false on a prod profile the openbao service must
	// not appear in the generated docker-compose.yml.
	cfg := minimalConfig()
	cfg.Profile = "prod"
	cfg.Secrets.Enabled = false

	compose := renderCompose(t, cfg)

	if bytes.Contains(compose, []byte("openbao:")) {
		t.Error("openbao service must not be present in compose when secrets.enabled is false")
	}
	if bytes.Contains(compose, []byte("VIBEWARDEN_SECRETS_OPENBAO_ADDRESS")) {
		t.Error("VIBEWARDEN_SECRETS_OPENBAO_ADDRESS must not be present in compose when secrets.enabled is false")
	}
}

func TestGenerate_DevProfile_AllowsNoSecrets(t *testing.T) {
	outputDir := t.TempDir()
	svc := generate.NewServiceWithCredentials(
		&fakeRenderer{},
		&fakeCredentialGenerator{creds: fixedCreds()},
		&fakeCredentialStore{},
	)
	cfg := minimalConfig()
	cfg.Profile = "dev"
	cfg.Secrets.Enabled = false

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Errorf("Generate() unexpected error for dev profile without secrets: %v", err)
	}
}

func TestGenerate_TLSProfile_AllowsNoSecrets(t *testing.T) {
	outputDir := t.TempDir()
	svc := generate.NewServiceWithCredentials(
		&fakeRenderer{},
		&fakeCredentialGenerator{creds: fixedCreds()},
		&fakeCredentialStore{},
	)
	cfg := minimalConfig()
	cfg.Profile = "tls"
	cfg.Secrets.Enabled = false

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Errorf("Generate() unexpected error for tls profile without secrets: %v", err)
	}
}

func TestGenerate_ProdProfile_WithSecretsEnabled_Succeeds(t *testing.T) {
	outputDir := t.TempDir()
	svc := generate.NewServiceWithCredentials(
		&fakeRenderer{},
		&fakeCredentialGenerator{creds: fixedCreds()},
		&fakeCredentialStore{},
	)
	cfg := minimalConfig()
	cfg.Profile = "prod"
	cfg.Secrets.Enabled = true

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Errorf("Generate() unexpected error for prod profile with secrets.enabled: %v", err)
	}
}

func TestGenerate_CredentialsWritten(t *testing.T) {
	outputDir := t.TempDir()
	store := &fakeCredentialStore{}
	svc := generate.NewServiceWithCredentials(
		&fakeRenderer{},
		&fakeCredentialGenerator{creds: fixedCreds()},
		store,
	)

	if err := svc.Generate(context.Background(), minimalConfig().ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	if store.written == nil {
		t.Fatal("CredentialStore.Write() was not called")
	}
	if store.written.PostgresPassword != fixedCreds().PostgresPassword {
		t.Errorf("stored PostgresPassword = %q, want %q", store.written.PostgresPassword, fixedCreds().PostgresPassword)
	}
}

func TestGenerate_CredentialGeneratorError_ReturnsError(t *testing.T) {
	outputDir := t.TempDir()
	svc := generate.NewServiceWithCredentials(
		&fakeRenderer{},
		&fakeCredentialGenerator{err: fmt.Errorf("rand failure")},
		&fakeCredentialStore{},
	)

	err := svc.Generate(context.Background(), minimalConfig().ToGeneratorInput(), outputDir)
	if err == nil {
		t.Fatal("Generate() expected error when credential generator fails, got nil")
	}
	if !strings.Contains(err.Error(), "generating credentials") {
		t.Errorf("Generate() error = %q, expected context about credential generation", err.Error())
	}
}

func TestGenerate_CredentialStoreError_ReturnsError(t *testing.T) {
	outputDir := t.TempDir()
	svc := generate.NewServiceWithCredentials(
		&fakeRenderer{},
		&fakeCredentialGenerator{creds: fixedCreds()},
		&fakeCredentialStore{writeErr: fmt.Errorf("disk full")},
	)

	err := svc.Generate(context.Background(), minimalConfig().ToGeneratorInput(), outputDir)
	if err == nil {
		t.Fatal("Generate() expected error when credential store fails, got nil")
	}
	if !strings.Contains(err.Error(), "writing credentials") {
		t.Errorf("Generate() error = %q, expected context about credential write", err.Error())
	}
}

func TestGenerate_EnvTemplateWritten(t *testing.T) {
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	cfg := minimalConfig()

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	envTemplatePath := filepath.Join(outputDir, ".env.template")
	if _, err := os.Stat(envTemplatePath); err != nil {
		t.Errorf("expected .env.template to exist: %v", err)
	}
}

func TestGenerate_EnvTemplateNoSecrets(t *testing.T) {
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	cfg := minimalConfig()
	cfg.Profile = "dev"

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, ".env.template"))
	if err != nil {
		t.Fatalf("reading .env.template: %v", err)
	}

	// Verify .env.template contains no credential-like keys.
	forbiddenKeys := []string{
		"POSTGRES_PASSWORD=",
		"KRATOS_SECRETS_COOKIE=",
		"KRATOS_SECRETS_CIPHER=",
		"GRAFANA_ADMIN_PASSWORD=",
		"OPENBAO_ROOT_TOKEN=",
		"OPENBAO_DEV_ROOT_TOKEN=", // old deprecated name must also be absent
	}
	for _, key := range forbiddenKeys {
		if bytes.Contains(data, []byte(key)) {
			t.Errorf(".env.template contains forbidden credential key %q", key)
		}
	}
}

func TestGenerate_EnvTemplateContainsProfile(t *testing.T) {
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	cfg := minimalConfig()
	cfg.Profile = "tls"

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, ".env.template"))
	if err != nil {
		t.Fatalf("reading .env.template: %v", err)
	}

	if !bytes.Contains(data, []byte("VIBEWARDEN_PROFILE=tls")) {
		t.Errorf(".env.template should contain VIBEWARDEN_PROFILE=tls, content:\n%s", data)
	}
}

func TestGenerate_SeedSecretsSourcesCredentials(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := secretsConfig(true, "openbao", headers, nil)

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "seed-secrets.sh"))
	if err != nil {
		t.Fatalf("reading seed-secrets.sh: %v", err)
	}

	// Verify the script sources the .credentials file.
	if !bytes.Contains(data, []byte(".credentials")) {
		t.Errorf("seed-secrets.sh should reference .credentials file, content:\n%s", data)
	}
	if !bytes.Contains(data, []byte(". \"$CREDS_FILE\"")) {
		t.Errorf("seed-secrets.sh should source credentials via '. \"$CREDS_FILE\"', content:\n%s", data)
	}
}

func TestGenerate_NoCredentialAdapters_SkipsCredentials(t *testing.T) {
	// When NewService (no credential adapters) is used, the .credentials file
	// must not be written; Generate should still succeed.
	outputDir := t.TempDir()
	svc := generate.NewService(&fakeRenderer{})
	cfg := minimalConfig()

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	credPath := filepath.Join(outputDir, ".credentials")
	if _, err := os.Stat(credPath); err == nil {
		t.Error("expected .credentials NOT to exist when no credential adapters are configured")
	}
}

// ---------------------------------------------------------------------------
// Mode-aware Kratos file generation — issue #386
// ---------------------------------------------------------------------------

// TestGenerate_NonKratosMode_NoKratosFiles verifies that when auth.mode is not
// "kratos", the generate service does not create the kratos/ directory or any
// Kratos-specific files.
func TestGenerate_NonKratosMode_NoKratosFiles(t *testing.T) {
	modes := []config.AuthMode{
		config.AuthModeNone,
		config.AuthModeJWT,
		config.AuthModeAPIKey,
	}

	for _, mode := range modes {
		t.Run(string(mode), func(t *testing.T) {
			dir := t.TempDir()
			outputDir := filepath.Join(dir, "generated")

			svc := generate.NewService(templateadapter.NewRenderer(configtemplates.FS))

			cfg := &config.Config{
				Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
				Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
				Auth: config.AuthConfig{
					Mode: mode,
				},
			}

			if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
				t.Fatalf("Generate() error = %v", err)
			}

			kratosDir := filepath.Join(outputDir, "kratos")
			if _, err := os.Stat(kratosDir); err == nil {
				t.Errorf("kratos/ directory exists for mode %q, want absent", mode)
			}

			kratosYML := filepath.Join(outputDir, "kratos", "kratos.yml")
			if _, err := os.Stat(kratosYML); err == nil {
				t.Errorf("kratos.yml exists for mode %q, want absent", mode)
			}

			schemaJSON := filepath.Join(outputDir, "kratos", "identity.schema.json")
			if _, err := os.Stat(schemaJSON); err == nil {
				t.Errorf("identity.schema.json exists for mode %q, want absent", mode)
			}
		})
	}
}

// TestGenerate_KratosMode_CreatesKratosFiles verifies that when auth.mode is
// "kratos", the generate service creates the Kratos-specific files as before.
func TestGenerate_KratosMode_CreatesKratosFiles(t *testing.T) {
	dir := t.TempDir()
	outputDir := filepath.Join(dir, "generated")

	svc := generate.NewService(templateadapter.NewRenderer(configtemplates.FS))

	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Kratos: config.KratosConfig{
			PublicURL: "http://localhost:4433",
			AdminURL:  "http://localhost:4434",
			DSN:       "postgres://kratos:secret@localhost:5432/kratos?sslmode=disable",
			SMTP:      config.KratosSMTPConfig{Host: "localhost", Port: 1025, From: "no-reply@vibewarden.local"},
		},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
		},
	}

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	for _, f := range []string{
		filepath.Join(outputDir, "kratos", "kratos.yml"),
		filepath.Join(outputDir, "kratos", "identity.schema.json"),
	} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("expected file %q to exist for kratos mode: %v", f, err)
		}
	}
}

// TestGenerate_Compose_KratosServicesPresent verifies that the generated
// docker-compose.yml includes Kratos services when auth.mode is "kratos".
func TestGenerate_Compose_KratosServicesPresent(t *testing.T) {
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Kratos: config.KratosConfig{
			PublicURL: "http://localhost:4433",
			AdminURL:  "http://localhost:4434",
			DSN:       "postgres://kratos:secret@localhost:5432/kratos?sslmode=disable",
			SMTP:      config.KratosSMTPConfig{Host: "localhost", Port: 1025, From: "no-reply@vibewarden.local"},
		},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
		},
	}

	compose := renderCompose(t, cfg)

	for _, want := range []string{"kratos:", "kratos-db:", "kratos-migrate:"} {
		if !bytes.Contains(compose, []byte(want)) {
			t.Errorf("expected %q to appear in docker-compose.yml for kratos mode", want)
		}
	}
}

// pgDumpAllCallRe matches a pg_dumpall invocation (a command at the start of a
// line), not a mention of it in a comment.
var pgDumpAllCallRe = regexp.MustCompile(`(?m)^\s*pg_dumpall\b`)

// healthcheckTestDirectiveRe matches the `test:` key of a compose healthcheck,
// anchored at the start of a line so a `#` comment that happens to contain the
// word cannot match. Asserting on the directive rather than on the surrounding
// region is deliberate: the kratos-db healthcheck carries a six-line comment
// that quotes both `pg_isready` and `-h 127.0.0.1`, so a region-wide
// `bytes.Contains` is satisfied by the prose alone.
var healthcheckTestDirectiveRe = regexp.MustCompile(`(?m)^[ \t]*test:[ \t]*.*$`)

// shellCode returns src with every whole-line `#` comment removed, so an
// assertion about a generated script matches its code and not the comment that
// explains it. Both upgrade scripts document the flags and helpers they use
// (`import.sh` mentions `pg_isready` in prose one line above the only call), so
// matching the raw file would let a regression that deletes the code and keeps
// the comment pass.
func shellCode(src []byte) []byte {
	lines := bytes.Split(src, []byte("\n"))
	code := make([][]byte, 0, len(lines))
	for _, line := range lines {
		if bytes.HasPrefix(bytes.TrimLeft(line, " \t"), []byte("#")) {
			continue
		}
		code = append(code, line)
	}
	return bytes.Join(code, []byte("\n"))
}

// localKratosConfig returns a Config whose generated stack owns its PostgreSQL
// container: auth.mode kratos, Kratos managed locally, no external database URL.
func localKratosConfig() *config.Config {
	return &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Kratos: config.KratosConfig{
			PublicURL: "http://localhost:4433",
			AdminURL:  "http://localhost:4434",
			DSN:       "postgres://kratos:secret@localhost:5432/kratos?sslmode=disable",
			SMTP:      config.KratosSMTPConfig{Host: "localhost", Port: 1025, From: "no-reply@vibewarden.local"},
		},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
		},
	}
}

// TestGenerate_Postgres_LiveServiceUsesUpstreamMountLayout asserts the shape of
// the kratos-db service after the PostgreSQL 19 upgrade (ADR-120).
//
// The mount path is the load-bearing part. The 18+ official images moved PGDATA
// to /var/lib/postgresql/<major>/docker and the VOLUME one level up
// (docker-library/postgres#1259), so a volume mounted at the old
// /var/lib/postgresql/data is no longer the data directory at all — the
// entrypoint refuses to start and flags it as an unused mount. Mounting one
// level up is also what lets the *next* major share this volume.
func TestGenerate_Postgres_LiveServiceUsesUpstreamMountLayout(t *testing.T) {
	compose := renderCompose(t, localKratosConfig())

	for _, want := range []string{
		"image: postgres:19-alpine",
		"kratos-db-store:/var/lib/postgresql\n",
		"kratos-db-store:\n",
		"kratos-db-dump:\n",
		"kratos-db-data:\n",
	} {
		if !bytes.Contains(compose, []byte(want)) {
			t.Errorf("kratos mode compose must contain %q\ncompose:\n%s", want, compose)
		}
	}

	if bytes.Contains(compose, []byte("kratos-db-data:/var/lib/postgresql/data")) {
		t.Errorf("kratos-db must not mount the pre-upgrade volume as its data directory\ncompose:\n%s", compose)
	}
	if bytes.Contains(compose, []byte("kratos-db-store:/var/lib/postgresql/data")) {
		t.Errorf("kratos-db must mount /var/lib/postgresql, not /var/lib/postgresql/data, on an 18+ image\ncompose:\n%s", compose)
	}
}

// TestGenerate_Postgres_HealthcheckProbesTCP pins the one detail that decides
// whether `depends_on: kratos-db: condition: service_healthy` means what
// kratos-db-import needs it to mean.
//
// On the first boot of an empty data directory — which is every run of the
// upgrade path — the official entrypoint runs initdb and then a temporary
// server started with `listen_addresses=”`, a unix socket and nothing else,
// before it stops that one and starts the real server on TCP. A socket-based
// `pg_isready -U kratos` answers "accepting connections" during that window, so
// compose marks kratos-db healthy, kratos-db-import starts, and its first psql
// over PGHOST dies with "connection refused"; `set -eu` then exits non-zero,
// kratos-migrate never runs, and the stack does not come up. Probing the TCP
// port cannot pass before the real postmaster is listening.
//
// This assertion is the deterministic half of the integration coverage: the
// end-to-end test can only lose that race by chance, this one cannot. It
// therefore has to hold on the `test:` directive alone — the comment above it
// in the template quotes `pg_isready -U kratos` and `-h 127.0.0.1` verbatim, so
// an assertion over the whole healthcheck block is satisfied by the prose and a
// regression to the socket probe would pass it.
func TestGenerate_Postgres_HealthcheckProbesTCP(t *testing.T) {
	compose := renderCompose(t, localKratosConfig())

	block := composeServiceBlock(t, compose, "kratos-db")

	healthIdx := bytes.Index(block, []byte("healthcheck:"))
	if healthIdx < 0 {
		t.Fatalf("kratos-db has no healthcheck; kratos-db-import waits on service_healthy\nblock:\n%s", block)
	}
	health := block[healthIdx:]

	directive := healthcheckTestDirectiveRe.Find(health)
	if directive == nil {
		t.Fatalf("kratos-db healthcheck has no test: directive\nhealthcheck:\n%s", health)
	}

	probe := []struct {
		token  string
		reason string
	}{
		{"pg_isready", "must call pg_isready"},
		{"-h 127.0.0.1", "must probe TCP (-h 127.0.0.1): a socket probe passes during the entrypoint's listen_addresses='' init phase, and kratos-db-import then connects over PGHOST and is refused"},
		{"-p 5432", "must name the port it probes"},
	}
	for _, p := range probe {
		if !bytes.Contains(directive, []byte(p.token)) {
			t.Errorf("kratos-db healthcheck %s\ntest directive:%s\nhealthcheck:\n%s", p.reason, directive, health)
		}
	}
}

// composeServiceBlock returns the body of one top-level service definition from
// a rendered compose file. The two-space indentation in the key is what keeps it
// from matching a `depends_on:` entry of the same name.
func composeServiceBlock(t *testing.T, compose []byte, service string) []byte {
	t.Helper()

	idx := bytes.Index(compose, []byte("\n  "+service+":\n"))
	if idx < 0 {
		t.Fatalf("%s service missing\ncompose:\n%s", service, compose)
	}
	block := compose[idx+1:]
	if next := bytes.Index(block, []byte("\n\n  ")); next >= 0 {
		block = block[:next]
	}
	return block
}

// TestGenerate_Postgres_UpgradeServices asserts the shape of the two one-shot
// upgrade services (ADR-120). Each assertion stands for a verified failure mode:
// without `user: "0:0"` pg_dump cannot create its output file on a fresh
// root-owned volume, without `command: []` the image's CMD is appended to the
// script's argv, without the profile every fresh stack pulls ~291 MB of
// PostgreSQL 17 for a container that exits immediately, and without the
// read-write legacy mount pg_ctl cannot start the old cluster at all.
func TestGenerate_Postgres_UpgradeServices(t *testing.T) {
	compose := renderCompose(t, localKratosConfig())

	mustContain := []string{
		"kratos-db-import:",
		`entrypoint: ["/bin/sh", "/postgres/import.sh"]`,
		"kratos-db-data:/legacy:ro",
		"./postgres/import.sh:/postgres/import.sh:ro",
		"PGHOST: kratos-db",
		// Without the pass-through, the documented
		// `VIBEWARDEN_PG_WAIT_SECONDS=300 docker compose up -d` sets a host
		// shell variable the container never sees.
		"VIBEWARDEN_PG_WAIT_SECONDS: ${VIBEWARDEN_PG_WAIT_SECONDS:-}",
		"kratos-db:\n        condition: service_healthy",
		"kratos-db-export:",
		"image: postgres:17-alpine  # vibewarden-legacy-pin",
		"- pg-upgrade",
		`entrypoint: ["/bin/sh", "/postgres/export.sh"]`,
		"./postgres/export.sh:/postgres/export.sh:ro",
		"kratos-db-dump:/dump",
		"command: []",
		`user: "0:0"`,
		// Kratos must not create its schema in the empty new cluster before the
		// restore has run.
		"kratos-db-import:\n        condition: service_completed_successfully",
	}
	for _, token := range mustContain {
		if !bytes.Contains(compose, []byte(token)) {
			t.Errorf("kratos mode compose must contain %q\ncompose:\n%s", token, compose)
		}
	}

	// The exporter's legacy mount is the one that must stay writable.
	exportIdx := bytes.Index(compose, []byte("\n  kratos-db-export:\n"))
	if exportIdx < 0 {
		t.Fatalf("kratos-db-export service missing\ncompose:\n%s", compose)
	}
	block := compose[exportIdx+1:]
	if next := bytes.Index(block, []byte("\n\n  ")); next >= 0 {
		block = block[:next]
	}
	if !bytes.Contains(block, []byte("- kratos-db-data:/legacy\n")) {
		t.Errorf("kratos-db-export must mount the legacy volume read-write; pg_ctl writes WAL and a pid file\nblock:\n%s", block)
	}
	if bytes.Contains(block, []byte("kratos-db-data:/legacy:ro")) {
		t.Errorf("kratos-db-export mounts the legacy volume read-only; the old cluster cannot start that way\nblock:\n%s", block)
	}

	// kratos-migrate must no longer wait on kratos-db directly, or it races the
	// restore.
	migrateIdx := bytes.Index(compose, []byte("\n  kratos-migrate:\n"))
	if migrateIdx < 0 {
		t.Fatalf("kratos-migrate service missing\ncompose:\n%s", compose)
	}
	migrateBlock := compose[migrateIdx+1:]
	if next := bytes.Index(migrateBlock, []byte("\n\n  ")); next >= 0 {
		migrateBlock = migrateBlock[:next]
	}
	if bytes.Contains(migrateBlock, []byte("kratos-db:\n        condition:")) {
		t.Errorf("kratos-migrate must depend on kratos-db-import, not on kratos-db\nblock:\n%s", migrateBlock)
	}
}

// TestGenerate_Postgres_UpgradeScriptsWritten verifies that the bundle actually
// carries the two scripts the compose services bind-mount, executable, and that
// each one keeps the guard its correctness depends on. Asserting on the content
// rather than on the call is deliberate: a script that renders but has lost its
// standard_conforming_strings check produces a dump PostgreSQL 19 silently
// refuses to load.
func TestGenerate_Postgres_UpgradeScriptsWritten(t *testing.T) {
	_, outputDir := renderComposeAndDir(t, localKratosConfig())

	cases := []struct {
		name        string
		mustContain []string
	}{
		{
			name: "export.sh",
			mustContain: []string{
				"EXPECTED_MAJOR=17",
				"show standard_conforming_strings",
				"postmaster.pid",
				"VIBEWARDEN_PG_FORCE_EXPORT",
				"gosu postgres",
			},
		},
		{
			name: "import.sh",
			mustContain: []string{
				"ON_ERROR_STOP=1",
				"--single-transaction",
				"docker compose --profile pg-upgrade run --rm kratos-db-export",
				"row-counts.env",
				// Defence in depth for the init-phase race the kratos-db
				// healthcheck also covers: this script is run by hand during a
				// recovery, where no healthcheck gates it at all.
				"wait_for_server",
				"pg_isready",
				// pg_isready's default connect timeout is 3s, so without -t 1
				// an attempt that hangs rather than being refused makes the
				// real bound a multiple of the VIBEWARDEN_PG_WAIT_SECONDS the
				// failure message names.
				"-t 1",
				"VIBEWARDEN_PG_WAIT_SECONDS must be a whole number",
				// Leading zeros are digits but not the number they look
				// like: busybox ash reads `010` as octal (8 seconds) and
				// aborts on `08` with a bare arithmetic syntax error.
				"0?*",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(outputDir, "postgres", tc.name)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("expected postgres/%s to exist: %v", tc.name, err)
			}
			// 0o755: the scripts re-exec themselves as uid 70 via gosu, which
			// on a Linux bind mount is "other" against the host owner/group.
			// 0o750 made `docker compose --profile pg-upgrade run --rm
			// kratos-db-export` exit 2 with no dump at all.
			if perm := info.Mode().Perm(); perm != 0o755 {
				t.Errorf("postgres/%s mode = %o, want 755 — uid 70 must be able to read it after gosu drops privileges", tc.name, perm)
			}
			data, err := os.ReadFile(path) // #nosec G304 -- path is built from t.TempDir()
			if err != nil {
				t.Fatalf("reading postgres/%s: %v", tc.name, err)
			}
			// Comments are stripped first: both scripts explain the guards
			// they carry, and the explanation quotes the same literals, so
			// matching the raw file would pass on the prose alone.
			code := shellCode(data)
			for _, want := range tc.mustContain {
				if !bytes.Contains(code, []byte(want)) {
					t.Errorf("postgres/%s is missing %q outside its comments:\n%s", tc.name, want, data)
				}
			}
		})
	}

	// pg_dumpall's CREATE ROLE / CREATE DATABASE statements collide with what
	// initdb already created from POSTGRES_USER/POSTGRES_DB on the new cluster,
	// which would force the restore to run with ON_ERROR_STOP off.
	data, err := os.ReadFile(filepath.Join(outputDir, "postgres", "export.sh")) // #nosec G304 -- path is built from t.TempDir()
	if err != nil {
		t.Fatalf("reading postgres/export.sh: %v", err)
	}
	if pgDumpAllCallRe.Match(data) {
		t.Errorf("export.sh calls pg_dumpall; it must dump the single database only:\n%s", data)
	}

	// The wait is only worth anything before the first query. `set -eu` means
	// one refused connection ends the script, so a wait placed after the
	// existence probe would never be reached on the boot that needs it.
	importData, err := os.ReadFile(filepath.Join(outputDir, "postgres", "import.sh")) // #nosec G304 -- path is built from t.TempDir()
	if err != nil {
		t.Fatalf("reading postgres/import.sh: %v", err)
	}
	importCode := shellCode(importData)
	wait := bytes.Index(importCode, []byte("if ! wait_for_server"))
	firstQuery := bytes.Index(importCode, []byte(`query "select count(*) from pg_tables`))
	switch {
	case wait < 0:
		t.Errorf("import.sh never calls wait_for_server; the first query runs against a server that may still be in its init phase:\n%s", importData)
	case firstQuery < 0:
		t.Errorf("import.sh no longer probes pg_tables before restoring; the live-data guard is gone:\n%s", importData)
	case wait > firstQuery:
		t.Errorf("import.sh waits for the server after its first query, which is too late under set -e:\n%s", importData)
	}
}

// waitSecondsGuardRe captures the `case "$WAIT_SECONDS" in ... esac` block that
// import.sh validates VIBEWARDEN_PG_WAIT_SECONDS with, so the test can run the
// real guard rather than a copy of it.
var waitSecondsGuardRe = regexp.MustCompile(`(?s)case "\$WAIT_SECONDS" in.*?\nesac`)

// TestGenerate_Postgres_ImportWaitSecondsGuard runs the generated guard under
// /bin/sh for the values that matter. A substring assertion on the case
// patterns cannot tell an accepting guard from a rejecting one, and the bug this
// covers (#1659) was exactly that: `08` matched no pattern, passed the guard,
// and then aborted the arithmetic with a bare `arithmetic syntax error`, while
// `010` was read as octal and silently waited 8 seconds instead of 10.
func TestGenerate_Postgres_ImportWaitSecondsGuard(t *testing.T) {
	_, outputDir := renderComposeAndDir(t, localKratosConfig())

	importData, err := os.ReadFile(filepath.Join(outputDir, "postgres", "import.sh")) // #nosec G304 -- path is built from t.TempDir()
	if err != nil {
		t.Fatalf("reading postgres/import.sh: %v", err)
	}
	guard := waitSecondsGuardRe.Find(shellCode(importData))
	if guard == nil {
		t.Fatalf("import.sh no longer carries a case guard on WAIT_SECONDS:\n%s", importData)
	}

	// fail() is stubbed: the real one prints a docs URL and exits 1, and only
	// the exit status is under test here.
	harness := "fail() { exit 1; }\nWAIT_SECONDS=\"$1\"\n" + string(guard) + "\nexit 0\n"

	tests := []struct {
		name       string
		value      string
		wantReject bool
	}{
		{"default", "120", false},
		{"zero", "0", false},
		{"upper bound", "999999", false},
		{"seven digits overflows", "1000000", true},
		{"empty", "", true},
		{"non numeric", "abc", true},
		{"trailing letter", "12a", true},
		{"negative", "-1", true},
		{"decimal", "1.5", true},
		{"leading space", " 120", true},
		// The three leading-zero cases from #1659.
		{"leading zero invalid octal", "08", true},
		{"leading zero valid octal", "010", true},
		{"double zero", "00", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// "--" is required: without it the shell claims "-1" as an
			// option of its own, exits 2 before reading the script, and the
			// negative case would score as a rejection the guard never made.
			cmd := exec.Command("/bin/sh", "-s", "--", tt.value) // #nosec G204 -- fixed interpreter, script read from the generated bundle
			cmd.Stdin = strings.NewReader(harness)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			runErr := cmd.Run()

			var exitErr *exec.ExitError
			if runErr != nil && !errors.As(runErr, &exitErr) {
				t.Fatalf("running the guard for %q: %v", tt.value, runErr)
			}

			// The harness exits 0 when the guard accepts and 1 from the
			// stubbed fail() when it rejects. Any other status comes from the
			// shell itself, which means the guard never ran.
			got := 0
			if exitErr != nil {
				got = exitErr.ExitCode()
			}
			want := 0
			if tt.wantReject {
				want = 1
			}
			if got != want {
				t.Errorf("guard for %q exited %d, want %d\nstderr: %s\nguard:\n%s",
					tt.value, got, want, stderr.String(), guard)
			}
		})
	}
}

// TestGenerate_Postgres_UpgradeArtifactsOmittedWhenNotOwned verifies that
// neither the scripts nor the services are emitted when VibeWarden does not own
// the PostgreSQL volume: an external database URL, external Kratos, or a
// non-kratos auth mode. Emitting an upgrade path for a database the user manages
// would be a dangling artifact at best and a destructive suggestion at worst.
func TestGenerate_Postgres_UpgradeArtifactsOmittedWhenNotOwned(t *testing.T) {
	external := localKratosConfig()
	external.Database.ExternalURL = "postgres://user:pass@db.example.com:5432/kratos?sslmode=require"

	externalKratos := localKratosConfig()
	externalKratos.Kratos.External = true

	noAuth := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Auth:     config.AuthConfig{Mode: config.AuthModeNone},
	}

	tests := []struct {
		name string
		cfg  *config.Config
	}{
		{"external database url", external},
		{"external kratos", externalKratos},
		{"auth mode none", noAuth},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			compose, outputDir := renderComposeAndDir(t, tt.cfg)

			for _, absent := range []string{
				"kratos-db-import:",
				"kratos-db-export:",
				"kratos-db-store:",
				"kratos-db-dump:",
				"postgres:17-alpine",
			} {
				if bytes.Contains(compose, []byte(absent)) {
					t.Errorf("compose contains %q, want absent\ncompose:\n%s", absent, compose)
				}
			}
			for _, name := range []string{"export.sh", "import.sh"} {
				if _, err := os.Stat(filepath.Join(outputDir, "postgres", name)); err == nil {
					t.Errorf("bundle contains postgres/%s, want absent", name)
				}
			}
		})
	}
}

// TestGenerate_Compose_KratosServicesAbsent verifies that the generated
// docker-compose.yml omits Kratos services when auth.mode is not "kratos".
func TestGenerate_Compose_KratosServicesAbsent(t *testing.T) {
	modes := []config.AuthMode{
		config.AuthModeNone,
		config.AuthModeJWT,
		config.AuthModeAPIKey,
	}

	for _, mode := range modes {
		t.Run(string(mode), func(t *testing.T) {
			cfg := &config.Config{
				Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
				Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
				Auth: config.AuthConfig{
					Mode: mode,
				},
			}

			compose := renderCompose(t, cfg)

			for _, absent := range []string{"kratos-db:", "kratos-migrate:", "oryd/kratos"} {
				if bytes.Contains(compose, []byte(absent)) {
					t.Errorf("docker-compose.yml contains %q for mode %q, want absent", absent, mode)
				}
			}
		})
	}
}

// TestGenerate_Compose_ExternalKratosOmitsLocalContainers verifies that when
// kratos.external is true the generated docker-compose.yml does not include the
// local Kratos, kratos-migrate, kratos-db, or seed-users containers, but the
// vibewarden service is still present.
func TestGenerate_Compose_ExternalKratosOmitsLocalContainers(t *testing.T) {
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Kratos: config.KratosConfig{
			External:  true,
			PublicURL: "https://kratos.example.com",
			AdminURL:  "https://kratos-admin.example.com",
		},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
		},
	}

	compose := renderCompose(t, cfg)

	// Local Kratos infrastructure must be absent.
	for _, absent := range []string{
		"kratos:",
		"kratos-db:",
		"kratos-migrate:",
		"seed-users:",
		"oryd/kratos",
		"kratos-db-data:",
	} {
		if bytes.Contains(compose, []byte(absent)) {
			t.Errorf("docker-compose.yml contains %q but it should be absent when kratos.external is true", absent)
		}
	}

	// vibewarden service must still be present.
	if !bytes.Contains(compose, []byte("vibewarden:")) {
		t.Error("expected 'vibewarden:' service to be present in docker-compose.yml")
	}
}

// TestGenerate_Compose_ExternalKratosSkipsKratosFiles verifies that when
// kratos.external is true the generate service does not write Kratos config
// files (kratos.yml, identity.schema.json) under the output directory.
func TestGenerate_Compose_ExternalKratosSkipsKratosFiles(t *testing.T) {
	outputDir := t.TempDir()
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Kratos: config.KratosConfig{
			External:  true,
			PublicURL: "https://kratos.example.com",
			AdminURL:  "https://kratos-admin.example.com",
		},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
		},
	}

	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	// kratos/ subdirectory must not exist.
	kratosDir := filepath.Join(outputDir, "kratos")
	if _, err := os.Stat(kratosDir); err == nil {
		t.Errorf("kratos/ directory %q should not be created when kratos.external is true", kratosDir)
	}

	// docker-compose.yml must exist.
	composePath := filepath.Join(outputDir, "docker-compose.yml")
	if _, err := os.Stat(composePath); err != nil {
		t.Errorf("docker-compose.yml should exist: %v", err)
	}
}

// TestGenerate_EgressIsolationOn verifies that when egress is enabled with
// network isolation on (the default), the generated docker-compose.yml uses
// the dual-network topology: vibewarden-internal (internal: true) and
// vibewarden-external, with the app on the internal network only and
// vibewarden bridging both.
func TestGenerate_EgressIsolationOn(t *testing.T) {
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		App:      config.AppConfig{Build: "."},
		Egress: config.EgressConfig{
			Enabled: true,
			Listen:  "127.0.0.1:8081",
		},
	}

	compose := renderCompose(t, cfg)

	mustContain := []string{
		"vibewarden-internal:",
		"internal: true",
		"vibewarden-external:",
		"HTTP_PROXY=http://vibewarden:8081",
		"HTTPS_PROXY=http://vibewarden:8081",
		"NO_PROXY=localhost,127.0.0.1,vibewarden",
		"VIBEWARDEN_EGRESS_LISTEN=0.0.0.0:8081",
	}
	for _, want := range mustContain {
		if !bytes.Contains(compose, []byte(want)) {
			t.Errorf("isolation-on compose missing %q", want)
		}
	}

	// The single "vibewarden:" network definition should NOT appear as a
	// top-level network (it will appear as a service name, so check the
	// networks: section specifically).
	if bytes.Contains(compose, []byte("\n  vibewarden:\n    driver: bridge\n")) {
		t.Error("isolation-on compose should not have single 'vibewarden' network")
	}
}

// TestGenerate_EgressIsolationOff verifies that when egress is enabled but
// network isolation is explicitly disabled, the generated docker-compose.yml
// uses a single bridge network and still injects proxy environment variables
// and VIBEWARDEN_EGRESS_LISTEN.
func TestGenerate_EgressIsolationOff(t *testing.T) {
	isolationOff := false
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		App:      config.AppConfig{Build: "."},
		Egress: config.EgressConfig{
			Enabled:          true,
			Listen:           "127.0.0.1:8081",
			NetworkIsolation: &isolationOff,
		},
	}

	compose := renderCompose(t, cfg)

	mustContain := []string{
		"HTTP_PROXY=http://vibewarden:8081",
		"HTTPS_PROXY=http://vibewarden:8081",
		"NO_PROXY=localhost,127.0.0.1,vibewarden",
		"VIBEWARDEN_EGRESS_LISTEN=0.0.0.0:8081",
	}
	for _, want := range mustContain {
		if !bytes.Contains(compose, []byte(want)) {
			t.Errorf("isolation-off compose missing %q", want)
		}
	}

	// Single network topology: "vibewarden" network, no "vibewarden-internal"
	// or "vibewarden-external".
	mustNotContain := []string{
		"vibewarden-internal:",
		"vibewarden-external:",
		"internal: true",
	}
	for _, absent := range mustNotContain {
		if bytes.Contains(compose, []byte(absent)) {
			t.Errorf("isolation-off compose should not contain %q", absent)
		}
	}
}

// TestGenerate_EgressDisabledNoProxyVars verifies that when egress is disabled,
// no proxy environment variables or VIBEWARDEN_EGRESS_LISTEN are injected.
func TestGenerate_EgressDisabledNoProxyVars(t *testing.T) {
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		App:      config.AppConfig{Build: "."},
		Egress:   config.EgressConfig{Enabled: false},
	}

	compose := renderCompose(t, cfg)

	mustNotContain := []string{
		"HTTP_PROXY=",
		"HTTPS_PROXY=",
		"NO_PROXY=",
		"VIBEWARDEN_EGRESS_LISTEN=",
	}
	for _, absent := range mustNotContain {
		if bytes.Contains(compose, []byte(absent)) {
			t.Errorf("egress-disabled compose should not contain %q", absent)
		}
	}
}

// renderComposeAndDir runs Generate with the real template renderer and returns
// both the docker-compose.yml contents and the output directory path so callers
// can inspect additional generated files.
func renderComposeAndDir(t *testing.T, cfg *config.Config) ([]byte, string) {
	t.Helper()
	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(outputDir, "docker-compose.yml"))
	if err != nil {
		t.Fatalf("reading docker-compose.yml: %v", err)
	}
	return data, outputDir
}

// prodSecretsConfig returns a Config with the prod profile and secrets enabled
// with the openbao store backend.
func prodSecretsConfig() *config.Config {
	return &config.Config{
		Profile:  "prod",
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Secrets: config.SecretsConfig{
			Enabled: true,
			Store:   "openbao",
			OpenBao: config.SecretsOpenBaoConfig{
				MountPath: "secret",
			},
		},
	}
}

func TestGenerate_OpenBaoProdMode_ServerCommand(t *testing.T) {
	cfg := prodSecretsConfig()
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("openbao:")) {
		t.Error("expected 'openbao:' service when secrets.enabled is true in prod profile")
	}
	if !bytes.Contains(compose, []byte(`"server"`)) {
		t.Error("expected server command in prod mode openbao service")
	}
	if !bytes.Contains(compose, []byte("config.hcl")) {
		t.Error("expected config.hcl volume mount in prod mode openbao service")
	}
}

func TestGenerate_OpenBaoProdMode_NoDevEnvVars(t *testing.T) {
	cfg := prodSecretsConfig()
	compose := renderCompose(t, cfg)

	if bytes.Contains(compose, []byte("BAO_DEV_ROOT_TOKEN_ID")) {
		t.Error("BAO_DEV_ROOT_TOKEN_ID must not appear in prod mode openbao service")
	}
	if bytes.Contains(compose, []byte("BAO_DEV_LISTEN_ADDRESS")) {
		t.Error("BAO_DEV_LISTEN_ADDRESS must not appear in prod mode openbao service")
	}
}

func TestGenerate_OpenBaoProdMode_PersistentVolume(t *testing.T) {
	cfg := prodSecretsConfig()
	compose := renderCompose(t, cfg)

	// openbao-store holds the live pebbledb database (ADR-119); the legacy
	// openbao-data volume stays declared and mounted into openbao-init, because
	// on an upgraded stack it is the only copy of the pre-migration data.
	if !bytes.Contains(compose, []byte("openbao-store:")) {
		t.Error("expected 'openbao-store:' named volume in prod mode")
	}
	if !bytes.Contains(compose, []byte("openbao-store:/openbao/data")) {
		t.Error("expected openbao-store volume mount on /openbao/data in prod mode")
	}
	if !bytes.Contains(compose, []byte("openbao-data:")) {
		t.Error("expected the legacy 'openbao-data:' named volume to be kept in prod mode — it holds the pre-migration secrets")
	}
	if !bytes.Contains(compose, []byte("openbao-data:/openbao/file")) {
		t.Error("expected openbao-data to stay mounted on /openbao/file as the migration source in prod mode")
	}
}

// TestGenerate_OpenBaoProdMode_InitService asserts the shape of the one-shot
// openbao-init service (ADR-119). Each assertion stands for a verified failure
// mode: without `user: "0:0"` the chown cannot run, without `command: []` the
// image's CMD is appended to the script's argv, without both mounts the
// migration has no source or no destination, and without the depends_on edge
// the server can start on a half-migrated or root-owned store.
func TestGenerate_OpenBaoProdMode_InitService(t *testing.T) {
	cfg := prodSecretsConfig()
	compose := renderCompose(t, cfg)

	mustContain := []string{
		"openbao-init:",
		`user: "0:0"`,
		`entrypoint: ["/bin/sh", "/openbao/init.sh"]`,
		"command: []",
		"openbao-data:/openbao/file",
		"openbao-store:/openbao/data",
		"./openbao/init.sh:/openbao/init.sh:ro",
		"./openbao/migrate.hcl:/openbao/migrate.hcl:ro",
		"openbao-init:\n        condition: service_completed_successfully",
	}
	for _, token := range mustContain {
		if !bytes.Contains(compose, []byte(token)) {
			t.Errorf("prod compose must contain %q\ncompose:\n%s", token, compose)
		}
	}

	// migrate.hcl must not reach /openbao/config: the image entrypoint passes
	// the whole directory to `bao server`, and a migrate stanza there stops the
	// server from booting.
	if bytes.Contains(compose, []byte("/openbao/config/migrate.hcl")) {
		t.Errorf("migrate.hcl must not be mounted inside /openbao/config\ncompose:\n%s", compose)
	}
}

// TestGenerate_OpenBaoProdMode_SeedSecretsRunsAsRoot asserts that seed-secrets
// pins the root user. It overrides the entrypoint with `sh`, so it never
// reaches the image entrypoint's `su-exec openbao` line, and from OpenBao 2.6.0
// the image's default user is uid 100 — which cannot write the 0600,
// host-uid-owned bind-mounted .credentials file (ADR-119).
func TestGenerate_OpenBaoProdMode_SeedSecretsRunsAsRoot(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := prodSecretsConfig()
	cfg.Secrets.Inject.Headers = headers
	compose := renderCompose(t, cfg)

	seedIdx := bytes.Index(compose, []byte("\n  seed-secrets:\n"))
	if seedIdx < 0 {
		t.Fatalf("seed-secrets service missing from prod compose\ncompose:\n%s", compose)
	}
	// Scope the assertion to the seed-secrets block so that openbao-init's own
	// `user: "0:0"` cannot satisfy it.
	block := compose[seedIdx+1:]
	if next := bytes.Index(block, []byte("\n\n  ")); next >= 0 {
		block = block[:next]
	}
	if !bytes.Contains(block, []byte(`user: "0:0"`)) {
		t.Errorf("seed-secrets must run as root so the .credentials write-back survives the uid-100 image\nseed-secrets block:\n%s", block)
	}
}

func TestGenerate_OpenBaoProdMode_IpcLockCapability(t *testing.T) {
	cfg := prodSecretsConfig()
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("IPC_LOCK")) {
		t.Error("expected IPC_LOCK capability in prod mode openbao service")
	}
}

func TestGenerate_OpenBaoDevMode_UsesDevEnvVars(t *testing.T) {
	cfg := secretsConfig(true, "openbao", nil, nil)
	// ensure no profile — defaults to dev behaviour
	cfg.Profile = "dev"
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("BAO_DEV_ROOT_TOKEN_ID")) {
		t.Error("expected BAO_DEV_ROOT_TOKEN_ID env var in dev mode openbao service")
	}
	if !bytes.Contains(compose, []byte("BAO_DEV_LISTEN_ADDRESS")) {
		t.Error("expected BAO_DEV_LISTEN_ADDRESS env var in dev mode openbao service")
	}
}

func TestGenerate_OpenBaoDevMode_NoServerCommand(t *testing.T) {
	cfg := secretsConfig(true, "openbao", nil, nil)
	cfg.Profile = ""
	compose := renderCompose(t, cfg)

	if bytes.Contains(compose, []byte(`"server"`)) {
		t.Error("server command must not appear in dev mode openbao service")
	}
}

func TestGenerate_OpenBaoDevMode_NoPersistentVolume(t *testing.T) {
	cfg := secretsConfig(true, "openbao", nil, nil)
	cfg.Profile = ""
	compose := renderCompose(t, cfg)

	if bytes.Contains(compose, []byte("openbao-data:")) {
		t.Error("openbao-data volume must not appear in dev mode")
	}
}

func TestGenerate_OpenBaoConfigHCL_GeneratedForProd(t *testing.T) {
	cfg := prodSecretsConfig()
	_, outputDir := renderComposeAndDir(t, cfg)

	hclPath := filepath.Join(outputDir, "openbao", "config.hcl")
	data, err := os.ReadFile(hclPath)
	if err != nil {
		t.Fatalf("expected openbao/config.hcl to exist: %v", err)
	}
	// pebbledb, not file: OpenBao 2.7.0 removed the `file` backend and a server
	// started against it exits with "unknown storage type file" (ADR-119).
	if !bytes.Contains(data, []byte(`storage "pebbledb"`)) {
		t.Errorf("openbao/config.hcl missing pebbledb storage backend: %s", data)
	}
	if !bytes.Contains(data, []byte(`path = "/openbao/data"`)) {
		t.Errorf("openbao/config.hcl missing /openbao/data storage path: %s", data)
	}
	if bytes.Contains(data, []byte(`storage "file"`)) {
		t.Errorf("openbao/config.hcl still declares the removed file storage backend: %s", data)
	}
	if !bytes.Contains(data, []byte(`listener "tcp"`)) {
		t.Errorf("openbao/config.hcl missing tcp listener: %s", data)
	}
	if !bytes.Contains(data, []byte("0.0.0.0:8200")) {
		t.Errorf("openbao/config.hcl missing bind address: %s", data)
	}
	if !bytes.Contains(data, []byte("api_addr")) {
		t.Errorf("openbao/config.hcl missing api_addr: %s", data)
	}
	// OpenBao 2.2.0+ rejects the disable_mlock directive entirely; it must not appear.
	if bytes.Contains(data, []byte("disable_mlock")) {
		t.Errorf("openbao/config.hcl must not contain disable_mlock: OpenBao 2.2.0+ rejects this directive: %s", data)
	}
}

// TestGenerate_OpenBaoMigrateHCL_GeneratedForProd asserts the content of the
// generated migrate.hcl — both stanzas, in the direction the upgrade needs.
// Reversing them would copy an empty pebbledb store over the legacy data.
func TestGenerate_OpenBaoMigrateHCL_GeneratedForProd(t *testing.T) {
	cfg := prodSecretsConfig()
	_, outputDir := renderComposeAndDir(t, cfg)

	data, err := os.ReadFile(filepath.Join(outputDir, "openbao", "migrate.hcl"))
	if err != nil {
		t.Fatalf("expected openbao/migrate.hcl to exist: %v", err)
	}
	for _, want := range []string{
		`storage_source "file"`,
		`path = "/openbao/file"`,
		`storage_destination "pebbledb"`,
		`path = "/openbao/data"`,
	} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("openbao/migrate.hcl missing %q: %s", want, data)
		}
	}
	if bytes.Index(data, []byte(`storage_source "file"`)) > bytes.Index(data, []byte(`storage_destination "pebbledb"`)) {
		t.Errorf("openbao/migrate.hcl declares the destination before the source: %s", data)
	}
}

// TestGenerate_OpenBaoInitScript_GeneratedForProd asserts the content and mode
// of the generated openbao/init.sh. The marker guard, the ambiguous-state
// bail-out and the chown-by-name are each a decision recorded in ADR-119, not
// incidental shell.
func TestGenerate_OpenBaoInitScript_GeneratedForProd(t *testing.T) {
	cfg := prodSecretsConfig()
	_, outputDir := renderComposeAndDir(t, cfg)

	initPath := filepath.Join(outputDir, "openbao", "init.sh")
	info, err := os.Stat(initPath)
	if err != nil {
		t.Fatalf("expected openbao/init.sh to exist: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o750 {
		t.Errorf("openbao/init.sh mode = %o, want 750", got)
	}

	data, err := os.ReadFile(initPath)
	if err != nil {
		t.Fatalf("reading openbao/init.sh: %v", err)
	}
	for _, want := range []string{
		"set -eu",
		".vibewarden-storage-migrated",
		"bao operator migrate -config=/openbao/migrate.hcl",
		"chown -R openbao:openbao",
		"exit 1",
	} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("openbao/init.sh missing %q: %s", want, data)
		}
	}
	// Third-party image: its uid is not VibeWarden's to pin numerically.
	if bytes.Contains(data, []byte("100:1000")) {
		t.Errorf("openbao/init.sh chowns by numeric uid; use the openbao:openbao name: %s", data)
	}
}

func TestGenerate_OpenBaoConfigHCL_NotGeneratedForDev(t *testing.T) {
	cfg := secretsConfig(true, "openbao", nil, nil)
	cfg.Profile = "dev"
	compose, outputDir := renderComposeAndDir(t, cfg)

	for _, name := range []string{"config.hcl", "migrate.hcl", "init.sh"} {
		if _, err := os.Stat(filepath.Join(outputDir, "openbao", name)); err == nil {
			t.Errorf("openbao/%s must not be generated in dev mode", name)
		}
	}
	// The dev profile runs OpenBao in in-memory dev mode, so there is no
	// storage volume to prepare and no init service to prepare it.
	if bytes.Contains(compose, []byte("openbao-init:")) {
		t.Errorf("openbao-init service must not appear in dev mode\ncompose:\n%s", compose)
	}
	if bytes.Contains(compose, []byte("openbao-store:")) {
		t.Errorf("openbao-store volume must not appear in dev mode\ncompose:\n%s", compose)
	}
}

func TestGenerate_OpenBaoConfigHCL_NotGeneratedWhenSecretsDisabled(t *testing.T) {
	cfg := minimalConfig()
	cfg.Profile = "prod"
	cfg.Secrets.Enabled = false
	_, outputDir := renderComposeAndDir(t, cfg)

	for _, name := range []string{"config.hcl", "migrate.hcl", "init.sh"} {
		if _, err := os.Stat(filepath.Join(outputDir, "openbao", name)); err == nil {
			t.Errorf("openbao/%s must not be generated when secrets.enabled is false", name)
		}
	}
}

// TestGenerate_SeedUsers_WrittenToScriptsSubdir verifies that when auth mode is
// "kratos" and Kratos is local, Generate writes scripts/seed-users.sh under the
// output directory. This is an artifact-test: it verifies the actual file exists
// on disk at the path the docker-compose.yml volume mount references.
func TestGenerate_SeedUsers_WrittenToScriptsSubdir(t *testing.T) {
	outputDir := t.TempDir()
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
			SeedDemoUsers:  true,
		},
	}

	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	seedUsersPath := filepath.Join(outputDir, "scripts", "seed-users.sh")
	if _, err := os.Stat(seedUsersPath); os.IsNotExist(err) {
		t.Errorf("expected scripts/seed-users.sh to exist at %s", seedUsersPath)
	}
}

// TestGenerate_SeedUsersFile_Permissions is the regression gate for issue #1346.
// seed-users.sh must be written with 0755 (rwxr-xr-x) so that the seed-users
// container (curlimages/curl, UID 100, not in owner group) can execute it.
// The wave-4 fix #1335 wrote 0750 (rwxr-x---), breaking execution on every fresh deploy.
func TestGenerate_SeedUsersFile_Permissions(t *testing.T) {
	outputDir := t.TempDir()
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
			SeedDemoUsers:  true,
		},
	}

	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	seedUsersPath := filepath.Join(outputDir, "scripts", "seed-users.sh")
	info, err := os.Stat(seedUsersPath)
	if err != nil {
		t.Fatalf("expected scripts/seed-users.sh to exist: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o755 {
		t.Errorf("scripts/seed-users.sh permissions = %04o, want 0755 — curlimages/curl (UID 100) must be able to execute it (issue #1346)", perm)
	}
}

// TestGenerate_SeedSecretsFile_Permissions verifies that seed-secrets.sh is
// written with 0750 (rwxr-x---). The seed-secrets container uses
// quay.io/openbao/openbao which runs as root, so 0750 is sufficient and
// intentional (defence-in-depth: no world-read for the secrets script).
func TestGenerate_SeedSecretsFile_Permissions(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := secretsConfig(true, "openbao", headers, nil)

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	seedPath := filepath.Join(outputDir, "seed-secrets.sh")
	info, err := os.Stat(seedPath)
	if err != nil {
		t.Fatalf("expected seed-secrets.sh to exist: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o750 {
		t.Errorf("seed-secrets.sh permissions = %04o, want 0750", perm)
	}
}

// TestGenerate_SeedUsers_NotWrittenWhenSeedDemoUsersFalse verifies that when
// auth.seed_demo_users is false (the default), scripts/seed-users.sh is NOT
// written even though auth.mode is "kratos" and Kratos is local. This ensures
// greenfield projects do not receive demo vibewarden.dev credentials in their
// Kratos instance unless they explicitly opt in.
func TestGenerate_SeedUsers_NotWrittenWhenSeedDemoUsersFalse(t *testing.T) {
	outputDir := t.TempDir()
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
			// SeedDemoUsers deliberately left false (zero value = default)
		},
	}

	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	seedUsersPath := filepath.Join(outputDir, "scripts", "seed-users.sh")
	if _, err := os.Stat(seedUsersPath); err == nil {
		t.Errorf("scripts/seed-users.sh should NOT exist when auth.seed_demo_users is false (default)")
	}
}

// TestGenerate_SeedUsers_NotWrittenWhenExternal verifies that when
// kratos.external is true, scripts/seed-users.sh is NOT written — the external
// Kratos instance manages its own identities.
func TestGenerate_SeedUsers_NotWrittenWhenExternal(t *testing.T) {
	outputDir := t.TempDir()
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Kratos: config.KratosConfig{
			External:  true,
			PublicURL: "https://kratos.example.com",
			AdminURL:  "https://kratos-admin.example.com",
		},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
			SeedDemoUsers:  true, // even with opt-in set, external=true must block generation
		},
	}

	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	seedUsersPath := filepath.Join(outputDir, "scripts", "seed-users.sh")
	if _, err := os.Stat(seedUsersPath); err == nil {
		t.Errorf("scripts/seed-users.sh should NOT exist when kratos.external is true")
	}
}

// TestGenerate_SeedUsers_NotWrittenWhenNotKratos verifies that when auth mode
// is not "kratos", scripts/seed-users.sh is not written.
func TestGenerate_SeedUsers_NotWrittenWhenNotKratos(t *testing.T) {
	for _, mode := range []config.AuthMode{config.AuthModeNone, config.AuthModeJWT, config.AuthModeAPIKey} {
		mode := mode
		t.Run(string(mode), func(t *testing.T) {
			outputDir := t.TempDir()
			cfg := &config.Config{
				Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
				Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
				Auth:     config.AuthConfig{Mode: mode},
			}

			svc := generate.NewService(realRenderer())
			if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
				t.Fatalf("Generate() unexpected error: %v", err)
			}

			seedUsersPath := filepath.Join(outputDir, "scripts", "seed-users.sh")
			if _, err := os.Stat(seedUsersPath); err == nil {
				t.Errorf("scripts/seed-users.sh should NOT exist for auth mode %q", mode)
			}
		})
	}
}

// TestGenerate_Compose_SeedUsersVolume_IsRelativePath is the regression guard
// for issue #1335. The seed-users compose volume must use a relative path so
// the bundle is portable across any host OS. Absolute paths (e.g.
// /var/folders/..., /Users/..., /tmp/...) would bind-mount a macOS-local temp
// directory and fail on Linux deploy targets.
func TestGenerate_Compose_SeedUsersVolume_IsRelativePath(t *testing.T) {
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
			SeedDemoUsers:  true,
		},
	}

	compose := renderCompose(t, cfg)

	// Positive assertion: volume must use relative path.
	wantPath := "./scripts/seed-users.sh:/seed-users.sh:ro"
	if !bytes.Contains(compose, []byte(wantPath)) {
		t.Errorf("docker-compose.yml seed-users volume must contain %q\ngot:\n%s", wantPath, compose)
	}

	// Regression guard: absolute macOS temp and user paths must not appear.
	forbiddenPatterns := []string{
		"/var/folders/",
		"/Users/",
		"/tmp/scripts/",
	}
	for _, pattern := range forbiddenPatterns {
		if bytes.Contains(compose, []byte(pattern)) {
			t.Errorf("docker-compose.yml seed-users volume contains forbidden absolute path %q — bundle would fail on Linux (issue #1335)\ngot:\n%s", pattern, compose)
		}
	}
}

// ---------------------------------------------------------------------------
// ADR-104: OpenBao prod init+unseal via seed-secrets — artifact tests
// ---------------------------------------------------------------------------

// TestGenerate_OpenBaoHealthcheck_UsesHTTPAPI is the regression guard for
// ADR-104 failure mode 1: the openbao healthcheck used to call `bao status`
// which exits 2 when uninitialised, blocking the docker-compose healthcheck
// on every fresh prod deploy. The fix replaces it with an HTTP API probe
// that accepts all non-error vault states via uninitcode=200&sealedcode=200.
func TestGenerate_OpenBaoHealthcheck_UsesHTTPAPI(t *testing.T) {
	tests := []struct {
		name string
		cfg  *config.Config
	}{
		{
			name: "dev profile",
			cfg:  secretsConfig(true, "openbao", nil, nil),
		},
		{
			name: "prod profile",
			cfg:  prodSecretsConfig(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			compose := renderCompose(t, tt.cfg)

			// Must use HTTP API with permissive status codes.
			if !bytes.Contains(compose, []byte("uninitcode=200")) {
				t.Errorf("openbao healthcheck must use HTTP API with uninitcode=200 (%s)\ngot:\n%s", tt.name, compose)
			}
			if !bytes.Contains(compose, []byte("sealedcode=200")) {
				t.Errorf("openbao healthcheck must use HTTP API with sealedcode=200 (%s)\ngot:\n%s", tt.name, compose)
			}
			if !bytes.Contains(compose, []byte("/v1/sys/health")) {
				t.Errorf("openbao healthcheck must call /v1/sys/health (%s)\ngot:\n%s", tt.name, compose)
			}

			// Must NOT use bao status (the old broken healthcheck).
			if bytes.Contains(compose, []byte("bao status")) {
				t.Errorf("openbao healthcheck must not use 'bao status' — it exits 2 when uninitialised (%s)\ngot:\n%s", tt.name, compose)
			}
		})
	}
}

// TestGenerate_SeedSecrets_ProdProfile_HasInitBlock verifies that the rendered
// seed-secrets.sh contains the prod-mode init+unseal preamble (ADR-104).
// This is the artifact test that pins the init block to the prod profile.
func TestGenerate_SeedSecrets_ProdProfile_HasInitBlock(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := secretsConfig(true, "openbao", headers, nil)
	cfg.Profile = "prod"

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "seed-secrets.sh"))
	if err != nil {
		t.Fatalf("reading seed-secrets.sh: %v", err)
	}

	// Must contain the init and unseal commands in the prod preamble.
	if !bytes.Contains(data, []byte("bao operator init")) {
		t.Errorf("seed-secrets.sh (prod) must contain 'bao operator init'\ngot:\n%s", data)
	}
	if !bytes.Contains(data, []byte("bao operator unseal")) {
		t.Errorf("seed-secrets.sh (prod) must contain 'bao operator unseal'\ngot:\n%s", data)
	}
	// Must be gated on VIBEWARDEN_PROFILE=prod (shell runtime gate).
	if !bytes.Contains(data, []byte("VIBEWARDEN_PROFILE")) {
		t.Errorf("seed-secrets.sh prod block must reference VIBEWARDEN_PROFILE\ngot:\n%s", data)
	}
}

// TestGenerate_SeedSecrets_DevProfile_NoInitBlock verifies that the rendered
// seed-secrets.sh gates the init+unseal block on VIBEWARDEN_PROFILE=prod even
// when generated with dev profile (ADR-104 — runtime gate, not template gate).
func TestGenerate_SeedSecrets_DevProfile_NoInitBlock(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := secretsConfig(true, "openbao", headers, nil)
	cfg.Profile = "dev"

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "seed-secrets.sh"))
	if err != nil {
		t.Fatalf("reading seed-secrets.sh: %v", err)
	}

	// The template uses a shell if-gate (runtime), not a Go template conditional,
	// so the init block text is always present but only executes in prod.
	// Assert the gate is present.
	if !bytes.Contains(data, []byte("VIBEWARDEN_PROFILE")) {
		t.Errorf("seed-secrets.sh must contain VIBEWARDEN_PROFILE gate\ngot:\n%s", data)
	}
}

// TestGenerate_SeedSecrets_HasWgetWaitLoop verifies that the wait loop uses
// wget (HTTP API) rather than `bao status` (ADR-104 failure mode 2).
func TestGenerate_SeedSecrets_HasWgetWaitLoop(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := secretsConfig(true, "openbao", headers, nil)

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "seed-secrets.sh"))
	if err != nil {
		t.Fatalf("reading seed-secrets.sh: %v", err)
	}

	// Wait loop must use wget + HTTP API, not `bao status`.
	if !bytes.Contains(data, []byte("wget")) {
		t.Errorf("seed-secrets.sh wait loop must use wget (HTTP API)\ngot:\n%s", data)
	}
	if !bytes.Contains(data, []byte("/v1/sys/health")) {
		t.Errorf("seed-secrets.sh wait loop must probe /v1/sys/health\ngot:\n%s", data)
	}
}

// TestGenerate_SeedSecrets_Compose_HasVIBEWARDEN_PROFILE verifies that the
// seed-secrets Compose service exposes VIBEWARDEN_PROFILE so the script can
// branch on prod vs dev (ADR-104).
func TestGenerate_SeedSecrets_Compose_HasVIBEWARDEN_PROFILE(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := secretsConfig(true, "openbao", headers, nil)
	cfg.Profile = "prod"
	compose := renderCompose(t, cfg)

	if !bytes.Contains(compose, []byte("VIBEWARDEN_PROFILE:")) {
		t.Errorf("seed-secrets service must expose VIBEWARDEN_PROFILE env var\ngot:\n%s", compose)
	}
}

// TestGenerate_CredentialsEnvFile_ContainsOPENBAO_ROOT_TOKEN verifies that
// the .env file written by Generate uses OPENBAO_ROOT_TOKEN (not the deprecated
// OPENBAO_DEV_ROOT_TOKEN) so Docker Compose variable interpolation works
// with the renamed credential (ADR-104).
func TestGenerate_CredentialsEnvFile_ContainsOPENBAO_ROOT_TOKEN(t *testing.T) {
	outputDir := t.TempDir()
	svc := generate.NewServiceWithCredentials(
		realRenderer(),
		&fakeCredentialGenerator{creds: fixedCreds()},
		&fakeCredentialStore{},
	)
	cfg := minimalConfig()

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	envData, err := os.ReadFile(filepath.Join(outputDir, ".env"))
	if err != nil {
		t.Fatalf("reading .env: %v", err)
	}

	if !bytes.Contains(envData, []byte("OPENBAO_ROOT_TOKEN=")) {
		t.Errorf(".env must contain OPENBAO_ROOT_TOKEN=\ngot:\n%s", envData)
	}
	if bytes.Contains(envData, []byte("OPENBAO_DEV_ROOT_TOKEN=")) {
		t.Errorf(".env must NOT contain deprecated OPENBAO_DEV_ROOT_TOKEN=\ngot:\n%s", envData)
	}
}

// TestGenerate_NoStaleDevTokenName verifies that neither the rendered
// docker-compose.yml nor seed-secrets.sh contain OPENBAO_DEV_ROOT_TOKEN in
// their variable references (ADR-104 migration check).
func TestGenerate_NoStaleDevTokenName(t *testing.T) {
	headers := []config.SecretsHeaderInjection{
		{SecretPath: "app/api-key", SecretKey: "value", Header: "X-API-Key"},
	}
	cfg := prodSecretsConfig()
	cfg.Secrets.Inject.Headers = headers

	compose := renderCompose(t, cfg)
	if bytes.Contains(compose, []byte("OPENBAO_DEV_ROOT_TOKEN")) {
		t.Errorf("docker-compose.yml must not contain stale OPENBAO_DEV_ROOT_TOKEN\ngot:\n%s", compose)
	}

	outputDir := t.TempDir()
	svc := generate.NewService(realRenderer())
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	seedData, err := os.ReadFile(filepath.Join(outputDir, "seed-secrets.sh"))
	if err != nil {
		t.Fatalf("reading seed-secrets.sh: %v", err)
	}
	if bytes.Contains(seedData, []byte("OPENBAO_DEV_ROOT_TOKEN")) {
		t.Errorf("seed-secrets.sh must not contain stale OPENBAO_DEV_ROOT_TOKEN\ngot:\n%s", seedData)
	}
}

// renderComposeWithVersion is like renderCompose but pre-applies
// SidecarImageRef(version) to cfg so the template receives the correct
// sidecar image reference. This mirrors what the CLI commands do after
// loadAndResolve (ADR-106).
func renderComposeWithVersion(t *testing.T, cfg *config.Config, version string) []byte {
	t.Helper()
	cfg.SidecarImage, cfg.SidecarPullPolicy = config.SidecarImageRef(version)
	return renderCompose(t, cfg)
}

// TestGenerate_SidecarImage_ReleasePins verifies that a release version
// produces a pinned image reference in docker-compose.yml and does NOT
// render pull_policy (ADR-106).
func TestGenerate_SidecarImage_ReleasePins(t *testing.T) {
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8443},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
	}
	compose := renderComposeWithVersion(t, cfg, "0.20.0")

	if !bytes.Contains(compose, []byte("image: ghcr.io/vibewarden/vibewarden:0.20.0")) {
		t.Errorf("release compose must contain pinned sidecar image; got:\n%s", compose)
	}
	if bytes.Contains(compose, []byte("pull_policy:")) {
		t.Errorf("release compose must NOT contain pull_policy (pinned tag is immutable); got:\n%s", compose)
	}
}

// TestGenerate_SidecarImage_DevFallback verifies that a dev build produces
// the :latest image reference AND pull_policy: always in docker-compose.yml
// (ADR-106).
func TestGenerate_SidecarImage_DevFallback(t *testing.T) {
	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8443},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
	}
	compose := renderComposeWithVersion(t, cfg, "dev")

	if !bytes.Contains(compose, []byte("image: ghcr.io/vibewarden/vibewarden:latest")) {
		t.Errorf("dev compose must contain :latest sidecar image; got:\n%s", compose)
	}
	if !bytes.Contains(compose, []byte("pull_policy: always")) {
		t.Errorf("dev compose must contain pull_policy: always; got:\n%s", compose)
	}
}

// limitsConfig returns a minimal Config with the given container resource caps.
func limitsConfig(mem string, cpu float64, pids int) *config.Config {
	return &config.Config{
		Server: config.ServerConfig{
			Host: "127.0.0.1", Port: 8080,
			MemLimit: mem, CPULimit: cpu, PidsLimit: pids,
		},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
	}
}

// vibewardenServiceBlock returns the `vibewarden:` service block from a
// rendered compose file, and the concatenation of every *other* service block.
// Used to prove the resource limits land on the sidecar and nowhere else.
func vibewardenServiceBlock(t *testing.T, compose []byte) (sidecar, others string) {
	t.Helper()

	lines := strings.Split(string(compose), "\n")
	inServices := false
	current := ""
	blocks := map[string][]string{}
	for _, line := range lines {
		switch {
		case line == "services:":
			inServices = true
			continue
		case !inServices:
			continue
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		case !strings.HasPrefix(line, " "):
			// A new top-level key (networks:, volumes:) ends the services map.
			inServices = false
			continue
		}
		// Service names are indented exactly two spaces.
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") &&
			strings.HasSuffix(strings.TrimSpace(line), ":") {
			current = strings.TrimSuffix(strings.TrimSpace(line), ":")
			continue
		}
		if current != "" {
			blocks[current] = append(blocks[current], line)
		}
	}

	if _, ok := blocks["vibewarden"]; !ok {
		t.Fatalf("no 'vibewarden' service found in rendered compose:\n%s", compose)
	}
	var otherLines []string
	for name, body := range blocks {
		if name == "vibewarden" {
			continue
		}
		otherLines = append(otherLines, body...)
	}
	return strings.Join(blocks["vibewarden"], "\n"), strings.Join(otherLines, "\n")
}

// TestGenerate_ResourceLimits_Defaults asserts the documented default caps land
// on the vibewarden service, together with the derived GOMEMLIMIT (ADR-111).
//
// This is a render-shape test: it localises a failure that the integration test
// in test/integration/compose_limits_test.go would only report as "the wrong
// number". Enforcement is proven there, via docker inspect.
func TestGenerate_ResourceLimits_Defaults(t *testing.T) {
	compose := renderCompose(t, limitsConfig("512MB", 1.0, 200))
	sidecar, _ := vibewardenServiceBlock(t, compose)

	for _, want := range []string{
		"mem_limit: 536870912",
		`cpus: "1"`,
		"pids_limit: 200",
		"- GOMEMLIMIT=483183820B",
	} {
		if !strings.Contains(sidecar, want) {
			t.Errorf("vibewarden service missing %q:\n%s", want, sidecar)
		}
	}
	// The human-readable value is preserved as a trailing comment.
	if !strings.Contains(sidecar, "# 512MB") {
		t.Errorf("expected the configured value echoed as a comment:\n%s", sidecar)
	}
}

// TestGenerate_ResourceLimits_OnlyOnSidecar is the scope guard: no other
// service in the generated compose file may gain any of the three keys.
func TestGenerate_ResourceLimits_OnlyOnSidecar(t *testing.T) {
	cfg := limitsConfig("512MB", 1.0, 200)
	cfg.App = config.AppConfig{Image: "ghcr.io/org/myapp:latest"}
	cfg.Secrets = config.SecretsConfig{Enabled: true, Store: "openbao"}
	cfg.RateLimit = config.RateLimitConfig{Enabled: true, Store: "redis"}

	compose := renderCompose(t, cfg)
	sidecar, others := vibewardenServiceBlock(t, compose)

	if others == "" {
		t.Fatal("expected at least one non-sidecar service in this fixture")
	}
	for _, key := range []string{"mem_limit:", "cpus:", "pids_limit:", "GOMEMLIMIT"} {
		if !strings.Contains(sidecar, key) {
			t.Errorf("vibewarden service missing %q:\n%s", key, sidecar)
		}
		if strings.Contains(others, key) {
			t.Errorf("%q must not appear on any non-vibewarden service:\n%s", key, others)
		}
	}
}

// TestGenerate_ResourceLimits_Disabled asserts that a disabled cap omits its
// key entirely rather than emitting an explicit 0 — Go templates treat the
// string "0" as truthy, so this guards a real foot-gun.
func TestGenerate_ResourceLimits_Disabled(t *testing.T) {
	tests := []struct {
		name       string
		cfg        *config.Config
		wantAbsent []string
	}{
		{
			name:       "all caps off",
			cfg:        limitsConfig("0", 0, 0),
			wantAbsent: []string{"mem_limit:", "cpus:", "pids_limit:", "GOMEMLIMIT"},
		},
		{
			name:       "empty mem limit off",
			cfg:        limitsConfig("", 1.0, 200),
			wantAbsent: []string{"mem_limit:", "GOMEMLIMIT"},
		},
		{
			name:       "cpu cap off",
			cfg:        limitsConfig("512MB", 0, 200),
			wantAbsent: []string{"cpus:"},
		},
		{
			name:       "pids cap off",
			cfg:        limitsConfig("512MB", 1.0, 0),
			wantAbsent: []string{"pids_limit:"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			compose := renderCompose(t, tt.cfg)
			sidecar, _ := vibewardenServiceBlock(t, compose)
			for _, key := range tt.wantAbsent {
				if strings.Contains(sidecar, key) {
					t.Errorf("%q must be omitted when the cap is disabled:\n%s", key, sidecar)
				}
			}
			if strings.Contains(sidecar, "mem_limit: 0") || strings.Contains(sidecar, "pids_limit: 0") {
				t.Errorf("a disabled cap must omit the key, not emit 0:\n%s", sidecar)
			}
		})
	}
}

// TestGenerate_ResourceLimits_ComposeStaysValidYAML guards the conditional
// blocks: with every cap off the environment list must still be well-formed.
func TestGenerate_ResourceLimits_ComposeStaysValidYAML(t *testing.T) {
	for _, cfg := range []*config.Config{
		limitsConfig("512MB", 1.0, 200),
		limitsConfig("0", 0, 0),
	} {
		compose := renderCompose(t, cfg)
		var doc map[string]any
		if err := yaml.Unmarshal(compose, &doc); err != nil {
			t.Fatalf("rendered compose is not valid YAML: %v\n%s", err, compose)
		}
		if _, ok := doc["services"]; !ok {
			t.Errorf("rendered compose has no services key:\n%s", compose)
		}
	}
}

// TestGenerate_OverrideRelativePathsResolveFromWorkingDir pins the documented
// contract from issue #1537, item 5: a relative overrides.* path resolves from
// the directory vibew runs in (the project root), NOT from the output
// directory .vibewarden/generated/. vibewarden.reference.yaml, the schema and
// docs/configuration.md all state this; this test is what keeps them honest.
func TestGenerate_OverrideRelativePathsResolveFromWorkingDir(t *testing.T) {
	projectRoot := t.TempDir()
	outputDir := filepath.Join(projectRoot, ".vibewarden", "generated")
	if err := os.MkdirAll(outputDir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	const fromRoot = "# compose override living in the project root"
	if err := os.WriteFile(filepath.Join(projectRoot, "compose.override.yml"), []byte(fromRoot), 0o600); err != nil {
		t.Fatalf("writing project-root override: %v", err)
	}
	// A decoy with the same relative name inside the output directory: if path
	// resolution were output-dir-relative, this is the file that would win.
	if err := os.WriteFile(filepath.Join(outputDir, "compose.override.yml"), []byte("# decoy"), 0o600); err != nil {
		t.Fatalf("writing decoy override: %v", err)
	}

	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(projectRoot); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	svc := generate.NewService(&fakeRenderer{})
	cfg := minimalConfig()
	cfg.Overrides.ComposeFile = "./compose.override.yml"

	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(outputDir, "docker-compose.yml"))
	if err != nil {
		t.Fatalf("reading docker-compose.yml: %v", err)
	}
	if string(data) != fromRoot {
		t.Errorf("relative overrides.compose_file resolved to %q, want the project-root file %q", string(data), fromRoot)
	}
}
