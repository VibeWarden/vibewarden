package bundle_test

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	credentialsadapter "github.com/vibewarden/vibewarden/internal/adapters/credentials"
	templateadapter "github.com/vibewarden/vibewarden/internal/adapters/template"
	bundleapp "github.com/vibewarden/vibewarden/internal/app/bundle"
	generateapp "github.com/vibewarden/vibewarden/internal/app/generate"
	configtemplates "github.com/vibewarden/vibewarden/internal/config/templates"
)

// Credential lifecycle of `vibew bundle` — ADR-115 / #1538.
//
// `vibew bundle` drives the same generator as `vibew dev`, so the reuse
// behaviour reaches the bundle output directory too. That is deliberate and
// pinned here, because it decides what two deploys of one project ship:
//
//   - a plain re-bundle into the same output directory keeps the credentials
//     already there, so a host that preserved its Postgres volume across
//     deploys keeps authenticating (the deploy-path form of the bug #1538
//     fixed locally);
//   - --overwrite rotates them, because it also drops the preserved .env —
//     the two halves of "treat this as a first run" must not disagree;
//   - a fresh output directory starts from nothing and therefore gets its own
//     independent set, which is the supported way to bundle for a second host.

// credentialKeys are the five keys written to .credentials.
var credentialKeys = []string{
	"POSTGRES_PASSWORD",
	"KRATOS_SECRETS_COOKIE",
	"KRATOS_SECRETS_CIPHER",
	"GRAFANA_ADMIN_PASSWORD",
	"OPENBAO_ROOT_TOKEN",
}

// readDotenv parses a dotenv-formatted file (.credentials or .env) into a map.
func readDotenv(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path) //nolint:gosec // test-owned temp path
	if err != nil {
		t.Fatalf("opening %s: %v", path, err)
	}
	defer func() { _ = f.Close() }() //nolint:errcheck // read-only close

	values := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		values[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scanning %s: %v", path, err)
	}
	return values
}

// readBundleCredentials reads the .credentials file from a bundle output
// directory and asserts all five keys are populated.
func readBundleCredentials(t *testing.T, outDir string) map[string]string {
	t.Helper()
	values := readDotenv(t, filepath.Join(outDir, ".credentials"))
	for _, key := range credentialKeys {
		if values[key] == "" {
			t.Fatalf("%s missing or empty in %s/.credentials", key, outDir)
		}
	}
	return values
}

// newCredentialBundleFixture writes a single-site project fixture and returns
// a factory for a bundle service backed by the production adapter stack (the
// same wiring cmd/bundle.go uses) plus the shared BundleOptions.
func newCredentialBundleFixture(t *testing.T) (func() *bundleapp.Service, bundleapp.BundleOptions) {
	t.Helper()

	projectDir := t.TempDir()
	baseYAML := `server:
  port: 8443
upstream:
  host: "0.0.0.0"
  port: 3000
tls:
  enabled: true
  provider: self-signed
app:
  image: "myapp:latest"
`
	basePath := filepath.Join(projectDir, "vibewarden.yaml")
	if err := os.WriteFile(basePath, []byte(baseYAML), 0o600); err != nil {
		t.Fatalf("writing base config: %v", err)
	}

	cfg, err := bundleapp.LoadMergedConfig(basePath, "")
	if err != nil {
		t.Fatalf("LoadMergedConfig: %v", err)
	}

	newService := func() *bundleapp.Service {
		gen := generateapp.NewServiceWithCredentials(
			templateadapter.NewRenderer(configtemplates.FS),
			credentialsadapter.NewGenerator(),
			credentialsadapter.NewStore(),
		).WithConfigSourcePath(basePath)
		return bundleapp.NewService(&fakeExecutor{}, gen)
	}

	return newService, bundleapp.BundleOptions{
		Config:      cfg,
		ConfigPath:  basePath,
		ProjectName: "myproject",
		SkipImage:   true,
	}
}

// TestBundle_CredentialsReusedInSameOutputDir pins the default: re-bundling
// into a directory that already holds .credentials changes no value, so a
// redeploy does not invalidate the remote Postgres volume.
func TestBundle_CredentialsReusedInSameOutputDir(t *testing.T) {
	newService, opts := newCredentialBundleFixture(t)
	opts.OutputDir = t.TempDir()

	if err := newService().Bundle(context.Background(), opts); err != nil {
		t.Fatalf("first Bundle() error = %v", err)
	}
	first := readBundleCredentials(t, opts.OutputDir)

	if err := newService().Bundle(context.Background(), opts); err != nil {
		t.Fatalf("second Bundle() error = %v", err)
	}
	second := readBundleCredentials(t, opts.OutputDir)

	for _, key := range credentialKeys {
		if first[key] != second[key] {
			t.Errorf("%s changed on a plain re-bundle (%q -> %q): the remote Postgres volume would stop authenticating",
				key, first[key], second[key])
		}
	}

	// The .env the generator writes next to docker-compose.yml must agree
	// with the reused .credentials, or Compose would interpolate a password
	// the database does not have.
	env := readDotenv(t, filepath.Join(opts.OutputDir, ".env"))
	if env["POSTGRES_PASSWORD"] != second["POSTGRES_PASSWORD"] {
		t.Errorf(".env POSTGRES_PASSWORD = %q, want the .credentials value %q",
			env["POSTGRES_PASSWORD"], second["POSTGRES_PASSWORD"])
	}
}

// TestBundle_Overwrite_RotatesCredentials pins the escape hatch: --overwrite
// drops the preserved .env, so the credentials behind it are rotated in the
// same run. Without this, --overwrite would hand the user a "first run" that
// silently kept the previous secrets.
func TestBundle_Overwrite_RotatesCredentials(t *testing.T) {
	newService, opts := newCredentialBundleFixture(t)
	opts.OutputDir = t.TempDir()

	if err := newService().Bundle(context.Background(), opts); err != nil {
		t.Fatalf("first Bundle() error = %v", err)
	}
	before := readBundleCredentials(t, opts.OutputDir)

	overwrite := opts
	overwrite.Overwrite = true
	if err := newService().Bundle(context.Background(), overwrite); err != nil {
		t.Fatalf("Bundle(--overwrite) error = %v", err)
	}
	after := readBundleCredentials(t, opts.OutputDir)

	for _, key := range credentialKeys {
		if before[key] == after[key] {
			t.Errorf("%s unchanged by --overwrite: the flag must rotate the credentials behind the replaced .env", key)
		}
	}

	env := readDotenv(t, filepath.Join(opts.OutputDir, ".env"))
	if env["POSTGRES_PASSWORD"] != after["POSTGRES_PASSWORD"] {
		t.Errorf(".env POSTGRES_PASSWORD = %q, want the rotated .credentials value %q",
			env["POSTGRES_PASSWORD"], after["POSTGRES_PASSWORD"])
	}
}

// TestBundle_FreshOutputDir_GetsIndependentCredentials pins the second
// supported way to get an independent credential set out of one project: a
// bundle written to a directory that holds no .credentials yet.
func TestBundle_FreshOutputDir_GetsIndependentCredentials(t *testing.T) {
	newService, opts := newCredentialBundleFixture(t)

	first := opts
	first.OutputDir = t.TempDir()
	if err := newService().Bundle(context.Background(), first); err != nil {
		t.Fatalf("Bundle() into first output dir error = %v", err)
	}

	second := opts
	second.OutputDir = t.TempDir()
	if err := newService().Bundle(context.Background(), second); err != nil {
		t.Fatalf("Bundle() into second output dir error = %v", err)
	}

	a := readBundleCredentials(t, first.OutputDir)
	b := readBundleCredentials(t, second.OutputDir)
	for _, key := range credentialKeys {
		if a[key] == b[key] {
			t.Errorf("%s identical across two empty output directories, want independent values", key)
		}
	}
}
