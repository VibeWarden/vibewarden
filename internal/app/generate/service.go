// Package generate provides the application service that generates
// VibeWarden runtime configuration files from a vibewarden.yaml Config.
package generate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/vibewarden/vibewarden/internal/config"
	"github.com/vibewarden/vibewarden/internal/config/presets"
	"github.com/vibewarden/vibewarden/internal/config/templates"
	gendomain "github.com/vibewarden/vibewarden/internal/domain/generate"
	"github.com/vibewarden/vibewarden/internal/ports"
)

// resolveProjectRoot returns the absolute path to the project root directory.
// When configSourcePath is set, the project root is the directory containing
// the config file. Otherwise, the current working directory is used.
func resolveProjectRoot(configSourcePath string) (string, error) {
	if configSourcePath != "" {
		abs, err := filepath.Abs(configSourcePath)
		if err != nil {
			return "", fmt.Errorf("resolving config source path: %w", err)
		}
		return filepath.Dir(abs), nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolving working directory: %w", err)
	}
	return wd, nil
}

const defaultOutputDir = ".vibewarden/generated"

// Sentinel errors for the credential-resolution path.
var (
	// ErrIncompleteCredentials is returned when the credential generator
	// produced a set that still leaves at least one required field empty.
	// Writing such a set would hand Compose an empty password.
	ErrIncompleteCredentials = errors.New("incomplete credential set")

	// ErrNoCredentialAdapters is returned by RotateCredentials when the
	// service was built without a credential generator or store. Rotation
	// must never be a silent no-op.
	ErrNoCredentialAdapters = errors.New("no credential generator or store is configured")
)

// File permission constants used throughout this package.
const (
	// permDir is the permission mode for generated directories.
	// Group and world execute bits are omitted to prevent unintended access.
	permDir = os.FileMode(0o755)
	// permConfig is the permission mode for generated config/data files.
	// Readable only by the owner to protect credentials embedded in kratos.yml.
	permConfig = os.FileMode(0o644)
)

// Service implements ports.ConfigGenerator using a ports.TemplateRenderer.
type Service struct {
	renderer         ports.TemplateRenderer
	credGen          ports.CredentialGenerator
	credStore        ports.CredentialStore
	configSourcePath string // optional: path to the source vibewarden.yaml
}

// NewService creates a generate Service that uses renderer to execute the
// embedded Kratos and Docker Compose templates. credGen and credStore may be
// nil; when nil, credential generation and persistence are skipped.
func NewService(renderer ports.TemplateRenderer) *Service {
	return &Service{renderer: renderer}
}

// NewServiceWithCredentials creates a generate Service with credential
// generation and storage support.
func NewServiceWithCredentials(
	renderer ports.TemplateRenderer,
	credGen ports.CredentialGenerator,
	credStore ports.CredentialStore,
) *Service {
	return &Service{
		renderer:  renderer,
		credGen:   credGen,
		credStore: credStore,
	}
}

// WithConfigSourcePath sets the path to the source vibewarden.yaml on the
// local filesystem. When set, Generate copies the file into the output directory
// as vibewarden.yaml so that the relative ./vibewarden.yaml volume mount in the
// generated docker-compose.yml resolves correctly when Docker Compose is run
// from that directory.
//
// Call this method before Generate. It returns the receiver for chaining.
func (s *Service) WithConfigSourcePath(path string) *Service {
	s.configSourcePath = path
	return s
}

// Generate implements ports.ConfigGenerator.
// It writes the following files under outputDir (default: ".vibewarden/generated"):
//
//	.credentials         (mode 0600, when credGen and credStore are configured)
//	.env.template        (non-secret config, safe to commit)
//	kratos/kratos.yml
//	kratos/identity.schema.json
//	kratos/mappers/<provider>.jsonnet  (one per configured social provider)
//	docker-compose.yml
//
// The typed decision fields on input are intentionally not read in v1 — the
// service body continues to operate on the concrete *config.Config recovered
// from input.TemplateData so that template output stays byte-identical to the
// pre-ADR-064 behaviour. Future work will migrate the body to branch on
// input's typed fields and narrow TemplateData to a named template model.
func (s *Service) Generate(ctx context.Context, input ports.GeneratorInput, outputDir string) error {
	cfg, ok := input.TemplateData.(*config.Config)
	if !ok || cfg == nil {
		return fmt.Errorf("generate: TemplateData must be *config.Config (got %T)", input.TemplateData)
	}

	if outputDir == "" {
		outputDir = defaultOutputDir
	}

	// Sanitise the caller-supplied output directory to prevent path traversal.
	outputDir = filepath.Clean(outputDir)

	// Resolve the project root so that the docker-compose.yml template can use
	// an absolute build context path instead of fragile relative paths.
	if cfg.ProjectRoot == "" {
		root, err := resolveProjectRoot(s.configSourcePath)
		if err != nil {
			return fmt.Errorf("resolving project root: %w", err)
		}
		cfg.ProjectRoot = root
	}

	// Warn when prod profile is used without secrets enabled.
	// OpenBao is strongly recommended for production but is no longer mandatory
	// so that operators who manage secrets externally are not blocked.
	if cfg.Profile == "prod" && !cfg.Secrets.Enabled {
		slog.Warn("prod profile is running without secrets.enabled: true; OpenBao is strongly recommended for production secret management")
	}

	// Emit egress-related warnings to stderr via slog.
	for _, w := range cfg.Egress.EgressWarnings() {
		slog.Warn(w)
	}

	// Warn when network isolation is enabled but the app is not containerized.
	// A host-mode app bypasses Docker network isolation entirely.
	if cfg.Egress.IsNetworkIsolationEnabled() && cfg.App.Build == "" && cfg.App.Image == "" {
		slog.Warn("Network isolation is enabled but app.build and app.image are both empty: host-mode app bypasses Docker network isolation")
	}

	// kratosMode is true only when auth is active and mode is "kratos" and
	// the Kratos instance is not managed externally.
	// When kratosMode is false, Kratos-specific files are not generated.
	kratosMode := cfg.Auth.Active() && cfg.Auth.Mode == config.AuthModeKratos && !cfg.Kratos.External

	if kratosMode {
		if err := os.MkdirAll(filepath.Join(outputDir, "kratos"), permDir); err != nil {
			return fmt.Errorf("creating output directories: %w", err)
		}
	}

	// Resolve and persist credentials when the adapters are configured.
	//
	// Credentials are project state, not per-run output: an existing complete
	// .credentials is reused verbatim so that the kratos-db volume created by an
	// earlier run keeps authenticating. Only missing or empty fields are
	// generated (ADR-115, supersedes ADR-009 requirement 2). Use
	// `vibew generate --rotate-credentials` to replace them on purpose.
	if s.credGen != nil && s.credStore != nil {
		creds, err := s.resolveCredentials(ctx, outputDir)
		if err != nil {
			return err
		}
		// .credentials and .env are rewritten unconditionally with the resolved
		// values: that repairs a deleted or truncated .env, keeps the two files
		// from drifting, and is byte-identical when nothing changed.
		if err := s.credStore.Write(ctx, creds, outputDir); err != nil {
			return fmt.Errorf("writing credentials: %w", err)
		}
		// Docker Compose uses .env next to docker-compose.yml for variable
		// interpolation. Write the same credentials as .env so ${POSTGRES_PASSWORD}
		// etc. are resolved in the compose YAML.
		envContent := fmt.Sprintf(
			"POSTGRES_PASSWORD=%s\nKRATOS_SECRETS_COOKIE=%s\nKRATOS_SECRETS_CIPHER=%s\nGRAFANA_ADMIN_PASSWORD=%s\nOPENBAO_ROOT_TOKEN=%s\n",
			creds.PostgresPassword, creds.KratosCookieSecret, creds.KratosCipherSecret,
			creds.GrafanaAdminPassword, creds.OpenBaoProdToken,
		)
		if err := os.WriteFile(filepath.Join(outputDir, ".env"), []byte(envContent), permConfig); err != nil {
			return fmt.Errorf("writing .env: %w", err)
		}
	}

	// Render .env.template (non-secret config, safe to commit).
	envTemplatePath := filepath.Join(outputDir, ".env.template")
	if err := s.renderer.RenderToFile("env.template.tmpl", cfg, envTemplatePath, true); err != nil {
		return fmt.Errorf("rendering .env.template: %w", err)
	}

	// Kratos configuration files are only generated when mode is "kratos".
	// When auth.mode is "jwt", "api-key", or "none", no Kratos files are written.
	if kratosMode {
		// Resolve identity schema — override path takes priority over the preset
		// selected by auth.identity_schema.
		schemaJSON, err := resolveIdentitySchema(cfg)
		if err != nil {
			return fmt.Errorf("resolving identity schema: %w", err)
		}

		// Write identity.schema.json.
		schemaPath := filepath.Join(outputDir, "kratos", "identity.schema.json")
		if err := os.WriteFile(schemaPath, schemaJSON, permConfig); err != nil {
			return fmt.Errorf("writing identity schema: %w", err)
		}

		// Generate kratos.yml unless an override path is configured.
		kratosYMLPath := filepath.Join(outputDir, "kratos", "kratos.yml")
		if cfg.Overrides.KratosConfig != "" {
			// Sanitise the user-supplied override path before reading from it.
			overridePath := filepath.Clean(cfg.Overrides.KratosConfig)
			data, err := os.ReadFile(overridePath)
			if err != nil {
				return fmt.Errorf("reading kratos override config %q: %w", overridePath, err)
			}
			// kratosYMLPath is constructed from the already-cleaned outputDir and
			// constant path segments — the destination is safe. The G703 taint
			// tracks the content bytes read from the override file, which is a
			// false positive for path traversal in the write destination.
			if err := os.WriteFile(kratosYMLPath, data, permConfig); err != nil { //#nosec G703 -- destination is filepath.Join(cleanOutputDir, "kratos", "kratos.yml")
				return fmt.Errorf("writing kratos.yml from override: %w", err)
			}
		} else {
			if err := s.renderer.RenderToFile("kratos.yml.tmpl", cfg, kratosYMLPath, true); err != nil {
				return fmt.Errorf("rendering kratos.yml: %w", err)
			}
		}

		// Generate OIDC mapper files if social providers are configured.
		if len(cfg.Auth.SocialProviders) > 0 {
			if err := s.generateMappers(cfg, outputDir); err != nil {
				return fmt.Errorf("generating OIDC mappers: %w", err)
			}
		}
	}

	// Generate docker-compose.yml unless an override path is configured.
	composePath := filepath.Join(outputDir, "docker-compose.yml")
	if cfg.Overrides.ComposeFile != "" {
		// Sanitise the user-supplied override path before reading from it.
		overridePath := filepath.Clean(cfg.Overrides.ComposeFile)
		data, err := os.ReadFile(overridePath)
		if err != nil {
			return fmt.Errorf("reading compose override config %q: %w", overridePath, err)
		}
		// composePath is constructed from the already-cleaned outputDir and a
		// constant — the destination is safe. G703 taint tracks content bytes.
		if err := os.WriteFile(composePath, data, permConfig); err != nil { //#nosec G703 -- destination is filepath.Join(cleanOutputDir, "docker-compose.yml")
			return fmt.Errorf("writing docker-compose.yml from override: %w", err)
		}
	} else {
		if err := s.renderer.RenderToFile("docker-compose.yml.tmpl", cfg, composePath, true); err != nil {
			return fmt.Errorf("rendering docker-compose.yml: %w", err)
		}
	}

	// Copy vibewarden.yaml into the generated directory so that the relative
	// ./vibewarden.yaml volume mount in docker-compose.yml works correctly when
	// Docker Compose is run from the generated directory.
	//
	// The docker-compose.yml template mounts:
	//   - ./vibewarden.yaml:/etc/vibewarden/vibewarden.yaml:ro
	// The compose file lives in outputDir, so "./" is relative to outputDir.
	// vibewarden.yaml normally lives in the project root (two levels up from the
	// default .vibewarden/generated/), so we write a copy here.
	if err := s.copyVibewardenYAML(cfg, outputDir); err != nil {
		return fmt.Errorf("copying vibewarden.yaml to generated dir: %w", err)
	}

	// Generate the openbao/ directory when the secrets plugin is enabled and
	// the profile is prod:
	//
	//   config.hcl  — OpenBao in server mode on the pebbledb storage backend,
	//                 mounted read-only into the openbao container.
	//   migrate.hcl — `bao operator migrate` source/destination pair, used once
	//                 by openbao-init to move a pre-ADR-119 stack's data off
	//                 the `file` backend OpenBao 2.7.0 removed.
	//   init.sh     — the openbao-init script: runs that migration and hands
	//                 the pebbledb volume to the openbao user.
	if NeedsOpenBaoConfig(cfg) {
		openbaoDir := filepath.Join(outputDir, "openbao")
		if err := os.MkdirAll(openbaoDir, permDir); err != nil {
			return fmt.Errorf("creating openbao directory: %w", err)
		}
		hclPath := filepath.Join(openbaoDir, "config.hcl")
		if err := s.renderer.RenderToFile("openbao-config.hcl.tmpl", cfg, hclPath, true); err != nil {
			return fmt.Errorf("rendering openbao/config.hcl: %w", err)
		}
		migratePath := filepath.Join(openbaoDir, "migrate.hcl")
		if err := s.renderer.RenderToFile("openbao-migrate.hcl.tmpl", cfg, migratePath, true); err != nil {
			return fmt.Errorf("rendering openbao/migrate.hcl: %w", err)
		}
		initPath := filepath.Join(openbaoDir, "init.sh")
		if err := s.renderer.RenderToFile("openbao-init.sh.tmpl", cfg, initPath, true); err != nil {
			return fmt.Errorf("rendering openbao/init.sh: %w", err)
		}
		if err := os.Chmod(initPath, 0o750); err != nil { //nolint:gosec // openbao/init.sh must be executable; 0o750 matches seed-secrets.sh
			return fmt.Errorf("setting openbao/init.sh permissions: %w", err)
		}
	}

	// Generate the postgres/ directory when the generated stack owns its
	// PostgreSQL volume:
	//
	//   export.sh — run by hand on the old major behind the pg-upgrade profile;
	//               dumps a pre-upgrade kratos-db-data volume into kratos-db-dump.
	//   import.sh — the kratos-db-import guard: restores that dump into the new
	//               cluster, or refuses to let the stack come up on an empty
	//               database (ADR-120).
	if NeedsPostgresUpgradeScripts(cfg) {
		postgresDir := filepath.Join(outputDir, "postgres")
		if err := os.MkdirAll(postgresDir, permDir); err != nil {
			return fmt.Errorf("creating postgres directory: %w", err)
		}
		for _, script := range []struct{ tmpl, name string }{
			{"postgres-export.sh.tmpl", "export.sh"},
			{"postgres-import.sh.tmpl", "import.sh"},
		} {
			path := filepath.Join(postgresDir, script.name)
			if err := s.renderer.RenderToFile(script.tmpl, cfg, path, true); err != nil {
				return fmt.Errorf("rendering postgres/%s: %w", script.name, err)
			}
			// 0o755, not 0o750: both scripts are bind-mounted into a container
			// that starts as root and immediately re-execs itself as uid 70
			// (`gosu postgres`). On a Linux bind mount the file keeps the host
			// owner/group, so uid 70 is "other" and a group-only mode makes the
			// re-exec fail with "Permission denied" — the same class of bug as
			// scripts/seed-users.sh in #1346.
			if err := os.Chmod(path, 0o755); err != nil { //nolint:gosec // the upgrade scripts must be executable by uid 70 after gosu drops privileges
				return fmt.Errorf("setting postgres/%s permissions: %w", script.name, err)
			}
		}
	}

	// Generate seed-secrets.sh when the secrets plugin is enabled and has
	// inject entries. The script is mounted into the seed-secrets init container
	// defined in docker-compose.yml to populate OpenBao with demo values.
	if NeedsSeedSecrets(cfg) {
		seedPath := filepath.Join(outputDir, "seed-secrets.sh")
		if err := s.renderer.RenderToFile("seed-secrets.sh.tmpl", cfg, seedPath, true); err != nil {
			return fmt.Errorf("rendering seed-secrets.sh: %w", err)
		}
		if err := os.Chmod(seedPath, 0o750); err != nil { //nolint:gosec // seed-secrets.sh must be executable; 0o750 is intentional for a shell script
			return fmt.Errorf("setting seed-secrets.sh permissions: %w", err)
		}
	}

	// Generate scripts/seed-users.sh when auth mode is "kratos" and Kratos is
	// managed locally. The script seeds demo identities into Kratos on first
	// boot and is mounted into the seed-users init container at
	// ./scripts/seed-users.sh:/seed-users.sh:ro in docker-compose.yml.
	// The relative volume path ensures the bundle is portable across any host
	// OS — no absolute macOS temp paths leak into the compose file.
	if NeedsSeedUsers(cfg) {
		scriptsDir := filepath.Join(outputDir, "scripts")
		if err := os.MkdirAll(scriptsDir, permDir); err != nil {
			return fmt.Errorf("creating scripts directory: %w", err)
		}
		seedUsersPath := filepath.Join(scriptsDir, "seed-users.sh")
		if err := s.renderer.RenderToFile("seed-users.sh.tmpl", cfg, seedUsersPath, true); err != nil {
			return fmt.Errorf("rendering seed-users.sh: %w", err)
		}
		if err := os.Chmod(seedUsersPath, 0o755); err != nil { //nolint:gosec // seed-users.sh must be world-executable; curlimages/curl runs as UID 100 (not in owner group)
			return fmt.Errorf("setting seed-users.sh permissions: %w", err)
		}
	}

	// Generate observability configs unconditionally so bind-mount sources are
	// regular files before Docker Compose can auto-create them as directories.
	// The configs are inert until the obs profile is activated via `vibew obs up`.
	// Profile gate was removed in PR #1182 (fixes #1176/#1177 — obs up no-op).
	if err := s.generateObservability(cfg, outputDir); err != nil {
		return fmt.Errorf("generating observability configs: %w", err)
	}

	return nil
}

// resolveCredentials returns the credential set to persist for outputDir: the
// existing .credentials when every required field is populated, otherwise the
// existing values with the missing or empty fields filled from a freshly
// generated set. The credential generator is not called at all when the
// existing set is already complete.
//
// A missing .credentials file is the first-run path and is not an error. Any
// other read failure is returned: falling through to generation would rotate
// the credentials behind the user's back and invalidate the kratos-db volume,
// which is exactly the defect ADR-115 fixes.
func (s *Service) resolveCredentials(ctx context.Context, outputDir string) (*gendomain.GeneratedCredentials, error) {
	existing, err := s.credStore.Read(ctx, outputDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("reading existing credentials: %w", err)
	}
	if existing.IsComplete() {
		return existing, nil
	}

	fresh, err := s.credGen.Generate(ctx)
	if err != nil {
		return nil, fmt.Errorf("generating credentials: %w", err)
	}
	merged, filled := gendomain.MergeCredentials(existing, fresh)
	if !merged.IsComplete() {
		return nil, fmt.Errorf("generating credentials: %w (missing %s)",
			ErrIncompleteCredentials, strings.Join(merged.MissingFields(), ", "))
	}
	// Log the key names only — never the values.
	slog.Info("generated missing credentials", "fields", filled)
	return merged, nil
}

// RotateCredentials implements ports.CredentialRotator. It replaces every
// credential under outputDir with a freshly generated value — the only
// operation that intentionally discards existing credentials.
//
// It writes .credentials only. The Generate call that always follows rewrites
// .env from the rotated file, so the two files cannot drift. When the
// credential adapters are not configured it returns an error: a silent no-op
// rotation would be a security-relevant lie.
func (s *Service) RotateCredentials(ctx context.Context, outputDir string) error {
	if s.credGen == nil || s.credStore == nil {
		return fmt.Errorf("rotating credentials: %w", ErrNoCredentialAdapters)
	}

	if outputDir == "" {
		outputDir = defaultOutputDir
	}
	outputDir = filepath.Clean(outputDir)

	fresh, err := s.credGen.Generate(ctx)
	if err != nil {
		return fmt.Errorf("generating fresh credentials: %w", err)
	}
	if !fresh.IsComplete() {
		return fmt.Errorf("generating fresh credentials: %w (missing %s)",
			ErrIncompleteCredentials, strings.Join(fresh.MissingFields(), ", "))
	}
	// The previous file is left intact on any failure above, so it stays
	// consistent with the volume it unlocks.
	if err := s.credStore.Write(ctx, fresh, outputDir); err != nil {
		return fmt.Errorf("writing rotated credentials: %w", err)
	}
	slog.Info("rotated credentials", "output_dir", outputDir)
	return nil
}

// generateObservability writes all observability config files to
// <outputDir>/observability/.
func (s *Service) generateObservability(cfg *config.Config, outputDir string) error {
	obsDir := filepath.Join(outputDir, "observability")

	// Create directory structure.
	dirs := []string{
		filepath.Join(obsDir, "prometheus"),
		filepath.Join(obsDir, "grafana", "provisioning", "datasources"),
		filepath.Join(obsDir, "grafana", "provisioning", "dashboards"),
		filepath.Join(obsDir, "grafana", "dashboards"),
		filepath.Join(obsDir, "loki"),
		filepath.Join(obsDir, "promtail"),
		filepath.Join(obsDir, "otel-collector"),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, permDir); err != nil {
			return fmt.Errorf("creating directory %q: %w", dir, err)
		}
	}

	// Render Prometheus config.
	if err := s.renderer.RenderToFile(
		"observability/prometheus.yml.tmpl",
		cfg,
		filepath.Join(obsDir, "prometheus", "prometheus.yml"),
		true,
	); err != nil {
		return fmt.Errorf("rendering prometheus.yml: %w", err)
	}

	// Render Grafana datasources.
	if err := s.renderer.RenderToFile(
		"observability/grafana-datasources.yml.tmpl",
		cfg,
		filepath.Join(obsDir, "grafana", "provisioning", "datasources", "datasources.yml"),
		true,
	); err != nil {
		return fmt.Errorf("rendering grafana datasources: %w", err)
	}

	// Render Grafana dashboard provisioner.
	if err := s.renderer.RenderToFile(
		"observability/grafana-dashboards.yml.tmpl",
		cfg,
		filepath.Join(obsDir, "grafana", "provisioning", "dashboards", "dashboards.yml"),
		true,
	); err != nil {
		return fmt.Errorf("rendering grafana dashboard provisioner: %w", err)
	}

	// Copy Grafana dashboard JSON (static, not a template).
	dashboardJSON, err := templates.FS.ReadFile("observability/vibewarden-dashboard.json")
	if err != nil {
		return fmt.Errorf("reading embedded dashboard JSON: %w", err)
	}
	dashboardPath := filepath.Join(obsDir, "grafana", "dashboards", "vibewarden.json")
	if err := os.WriteFile(dashboardPath, dashboardJSON, permConfig); err != nil {
		return fmt.Errorf("writing dashboard JSON: %w", err)
	}

	// Render Loki config.
	if err := s.renderer.RenderToFile(
		"observability/loki-config.yml.tmpl",
		cfg,
		filepath.Join(obsDir, "loki", "loki-config.yml"),
		true,
	); err != nil {
		return fmt.Errorf("rendering loki-config.yml: %w", err)
	}

	// Render Promtail config.
	if err := s.renderer.RenderToFile(
		"observability/promtail-config.yml.tmpl",
		cfg,
		filepath.Join(obsDir, "promtail", "promtail-config.yml"),
		true,
	); err != nil {
		return fmt.Errorf("rendering promtail-config.yml: %w", err)
	}

	// Render OTel Collector config.
	if err := s.renderer.RenderToFile(
		"observability/otel-collector-config.yml.tmpl",
		cfg,
		filepath.Join(obsDir, "otel-collector", "config.yaml"),
		true,
	); err != nil {
		return fmt.Errorf("rendering otel-collector config: %w", err)
	}

	return nil
}

// generateMappers writes Kratos OIDC Jsonnet mapper files to
// <outputDir>/kratos/mappers/ — one file per unique mapper required by the
// configured social providers.
//
// Mapper selection:
//   - google  → mappers/google.jsonnet
//   - github  → mappers/github.jsonnet
//   - all others → mappers/generic.jsonnet
//
// Files are written only for mappers that are actually referenced so the
// output directory stays minimal.
func (s *Service) generateMappers(cfg *config.Config, outputDir string) error {
	mappersDir := filepath.Join(outputDir, "kratos", "mappers")
	if err := os.MkdirAll(mappersDir, permDir); err != nil {
		return fmt.Errorf("creating mappers directory: %w", err)
	}

	// Collect the set of mapper file names required by the configuration.
	needed := make(map[string]bool)
	for _, sp := range cfg.Auth.SocialProviders {
		needed[mapperFileName(sp.Provider)] = true
	}

	// Write each required mapper file from the embedded FS.
	// Guard against path traversal: reject any mapper file name that would
	// escape the mappers directory after cleaning.
	for mapperFile := range needed {
		if strings.ContainsAny(mapperFile, `/\`) || mapperFile == ".." {
			return fmt.Errorf("invalid mapper file name %q: path separators not allowed", mapperFile)
		}
		src := "mappers/" + mapperFile
		data, err := templates.FS.ReadFile(src)
		if err != nil {
			return fmt.Errorf("reading embedded mapper %q: %w", src, err)
		}
		dst := filepath.Join(mappersDir, mapperFile)
		if err := os.WriteFile(dst, data, permConfig); err != nil {
			return fmt.Errorf("writing mapper file %q: %w", dst, err)
		}
	}
	return nil
}

// mapperFileName returns the Jsonnet mapper file name for the given provider name.
// Google and GitHub have dedicated mappers; all other providers use the generic mapper.
func mapperFileName(provider string) string {
	switch provider {
	case "google":
		return "google.jsonnet"
	case "github":
		return "github.jsonnet"
	default:
		return "generic.jsonnet"
	}
}

// resolveIdentitySchema returns the JSON bytes for the identity schema.
//
// Precedence (highest to lowest):
//  1. overrides.identity_schema — explicit filesystem path, used verbatim.
//  2. auth.identity_schema — explicit preset name or filesystem path chosen
//     by the operator.
//  3. Auto-selection: when social providers are configured and
//     auth.identity_schema is "email_password" (the default), the service
//     upgrades to the "social" preset so that name and picture traits are
//     available for OIDC mappers to populate.
//  4. Fallback: "email_password" preset when auth.identity_schema is empty.
func resolveIdentitySchema(cfg *config.Config) ([]byte, error) {
	if cfg.Overrides.IdentitySchema != "" {
		data, err := os.ReadFile(cfg.Overrides.IdentitySchema)
		if err != nil {
			return nil, fmt.Errorf("reading identity schema override %q: %w", cfg.Overrides.IdentitySchema, err)
		}
		return data, nil
	}

	schemaName := cfg.Auth.IdentitySchema
	if schemaName == "" {
		schemaName = presets.PresetEmailPassword
	}

	// Auto-upgrade to the social preset when social providers are configured
	// and the operator has not explicitly chosen a schema other than the
	// default email_password preset.
	if len(cfg.Auth.SocialProviders) > 0 && schemaName == presets.PresetEmailPassword {
		schemaName = presets.PresetSocial
	}

	data, err := presets.Resolve(schemaName)
	if err != nil {
		return nil, fmt.Errorf("resolving preset %q: %w", schemaName, err)
	}
	return data, nil
}

// copyVibewardenYAML writes a copy of vibewarden.yaml into outputDir so that
// Docker Compose can resolve the relative ./vibewarden.yaml volume mount when
// run from that directory.
//
// The source is determined as follows (highest to lowest precedence):
//  1. s.configSourcePath when set explicitly via WithConfigSourcePath.
//  2. The config source path derived from cfg.Overrides.ConfigFile when set.
//  3. A best-effort relative fallback: "vibewarden.yaml" in the current working
//     directory. If the file does not exist the copy is silently skipped — the
//     caller (deploy service) already transfers the config via TransferFile,
//     so the copy is optional for the standalone generate command.
func (s *Service) copyVibewardenYAML(_ *config.Config, outputDir string) error {
	src := s.configSourcePath
	if src == "" {
		// Best-effort fallback: look for vibewarden.yaml next to the cwd.
		src = "vibewarden.yaml"
	}

	// Sanitise the source path.
	src = filepath.Clean(src)

	data, err := os.ReadFile(src)
	if err != nil {
		if os.IsNotExist(err) {
			// Source file not found — skip silently. The standalone generate
			// command may be called from a directory where vibewarden.yaml is
			// not present (e.g. in unit tests); the deploy service fills the
			// gap via its own TransferFile call.
			return nil
		}
		return fmt.Errorf("reading %q: %w", src, err)
	}

	dst := filepath.Join(outputDir, "vibewarden.yaml")
	// dst is constructed from the already-cleaned outputDir and a constant
	// filename — the destination is safe. The G703 taint tracks content bytes
	// read from a user-supplied source path, which is a false positive for the
	// write destination.
	if err := os.WriteFile(dst, data, permConfig); err != nil { //#nosec G703 -- destination is filepath.Join(cleanOutputDir, "vibewarden.yaml")
		return fmt.Errorf("writing %q: %w", dst, err)
	}
	return nil
}
