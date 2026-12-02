package generate_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	credentialsadapter "github.com/vibewarden/vibewarden/internal/adapters/credentials"
	"github.com/vibewarden/vibewarden/internal/app/generate"
	gendomain "github.com/vibewarden/vibewarden/internal/domain/generate"
)

// ---------------------------------------------------------------------------
// Credential reuse — ADR-115 (supersedes ADR-009 requirement 2)
//
// These tests encode the current requirement: credentials are generated once
// per project and rotated only on request. They replace the previous
// expectation that every `vibew generate` run produced fresh values, which is
// what invalidated the kratos-db volume on the second `vibew dev` (#1538).
// ---------------------------------------------------------------------------

// countingCredentialGenerator returns a distinct credential set on every call
// and records how many times it was called, so a test can assert that an
// existing complete .credentials short-circuits generation entirely.
type countingCredentialGenerator struct {
	calls int
	err   error
}

func (g *countingCredentialGenerator) Generate(_ context.Context) (*gendomain.GeneratedCredentials, error) {
	g.calls++
	if g.err != nil {
		return nil, g.err
	}
	n := g.calls
	return &gendomain.GeneratedCredentials{
		PostgresPassword:     fmt.Sprintf("pg-pass-%d", n),
		KratosCookieSecret:   fmt.Sprintf("cookie-secret-%d", n),
		KratosCipherSecret:   fmt.Sprintf("cipher-secret-%d", n),
		GrafanaAdminPassword: fmt.Sprintf("grafana-pass-%d", n),
		OpenBaoProdToken:     fmt.Sprintf("bao-token-%d", n),
	}, nil
}

// readErrorStore wraps the real Store but fails Read with a non-ErrNotExist
// error, standing in for a permission or I/O failure on .credentials.
type readErrorStore struct {
	inner   *credentialsadapter.Store
	readErr error
	writes  int
}

func (s *readErrorStore) Write(ctx context.Context, creds *gendomain.GeneratedCredentials, outputDir string) error {
	s.writes++
	return s.inner.Write(ctx, creds, outputDir)
}

func (s *readErrorStore) Read(_ context.Context, _ string) (*gendomain.GeneratedCredentials, error) {
	return nil, s.readErr
}

// readCredentialsFile returns the parsed dotenv key/value pairs of the named
// file in dir, ignoring comments and blank lines.
func readCredentialsFile(t *testing.T, dir, name string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	values := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			values[parts[0]] = parts[1]
		}
	}
	return values
}

// generateInto runs the service once against outputDir with the minimal config.
func generateInto(t *testing.T, svc *generate.Service, outputDir string) {
	t.Helper()
	if err := svc.Generate(context.Background(), minimalConfig().ToGeneratorInput(), outputDir); err != nil {
		t.Fatalf("Generate() unexpected error: %v", err)
	}
}

// TestGenerate_CredentialsReusedAcrossRuns is the inverse of the pre-ADR-115
// requirement: a second Generate against the same output directory must not
// change a single credential value, and must not call the generator at all.
func TestGenerate_CredentialsReusedAcrossRuns(t *testing.T) {
	outputDir := t.TempDir()
	gen := &countingCredentialGenerator{}
	svc := generate.NewServiceWithCredentials(realRenderer(), gen, credentialsadapter.NewStore())

	generateInto(t, svc, outputDir)
	if gen.calls != 1 {
		t.Fatalf("credential generator called %d times on first run, want 1", gen.calls)
	}
	firstCreds, err := os.ReadFile(filepath.Join(outputDir, ".credentials"))
	if err != nil {
		t.Fatalf("reading .credentials after first run: %v", err)
	}
	firstEnv, err := os.ReadFile(filepath.Join(outputDir, ".env"))
	if err != nil {
		t.Fatalf("reading .env after first run: %v", err)
	}

	generateInto(t, svc, outputDir)

	if gen.calls != 1 {
		t.Errorf("credential generator called %d times across two runs, want 1 — credentials must be reused", gen.calls)
	}
	secondCreds, err := os.ReadFile(filepath.Join(outputDir, ".credentials"))
	if err != nil {
		t.Fatalf("reading .credentials after second run: %v", err)
	}
	if string(secondCreds) != string(firstCreds) {
		t.Errorf(".credentials changed between runs:\nfirst:\n%s\nsecond:\n%s", firstCreds, secondCreds)
	}
	secondEnv, err := os.ReadFile(filepath.Join(outputDir, ".env"))
	if err != nil {
		t.Fatalf("reading .env after second run: %v", err)
	}
	if string(secondEnv) != string(firstEnv) {
		t.Errorf(".env changed between runs:\nfirst:\n%s\nsecond:\n%s", firstEnv, secondEnv)
	}
}

// TestGenerate_PartialCredentials_FillsOnlyMissingFields covers the
// hand-truncated / partially written file: the empty fields are backfilled and
// every other value stays byte-identical.
func TestGenerate_PartialCredentials_FillsOnlyMissingFields(t *testing.T) {
	tests := []struct {
		name    string
		missing []string
	}{
		{"one missing field", []string{"POSTGRES_PASSWORD"}},
		{"two missing fields", []string{"KRATOS_SECRETS_COOKIE", "OPENBAO_ROOT_TOKEN"}},
		{"all but one missing", []string{
			"POSTGRES_PASSWORD",
			"KRATOS_SECRETS_COOKIE",
			"KRATOS_SECRETS_CIPHER",
			"GRAFANA_ADMIN_PASSWORD",
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outputDir := t.TempDir()
			gen := &countingCredentialGenerator{}
			svc := generate.NewServiceWithCredentials(realRenderer(), gen, credentialsadapter.NewStore())

			generateInto(t, svc, outputDir)
			before := readCredentialsFile(t, outputDir, ".credentials")

			// Blank out the selected keys in place, leaving the rest alone.
			blankKeys(t, filepath.Join(outputDir, ".credentials"), tt.missing)

			generateInto(t, svc, outputDir)
			after := readCredentialsFile(t, outputDir, ".credentials")

			blanked := make(map[string]bool, len(tt.missing))
			for _, key := range tt.missing {
				blanked[key] = true
			}
			for _, key := range gendomain.RequiredCredentialFields() {
				switch {
				case blanked[key]:
					if after[key] == "" {
						t.Errorf("%s was not backfilled", key)
					}
					if after[key] == before[key] {
						t.Errorf("%s was expected to be regenerated but is unchanged", key)
					}
				default:
					if after[key] != before[key] {
						t.Errorf("%s changed from %q to %q; untouched fields must be preserved",
							key, before[key], after[key])
					}
				}
			}

			// .env must track the resolved values exactly.
			env := readCredentialsFile(t, outputDir, ".env")
			for _, key := range gendomain.RequiredCredentialFields() {
				if env[key] != after[key] {
					t.Errorf(".env %s = %q, want %q (must match .credentials)", key, env[key], after[key])
				}
			}
		})
	}
}

// blankKeys rewrites path, replacing the value of each named dotenv key with
// the empty string. It mimics a truncated or hand-edited .credentials.
func blankKeys(t *testing.T, path string, keys []string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	blanked := make(map[string]bool, len(keys))
	for _, key := range keys {
		blanked[key] = true
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 && blanked[parts[0]] {
			lines[i] = parts[0] + "="
		}
	}
	//nolint:gosec // G703 false positive: path is filepath.Join(t.TempDir(), ".credentials")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

// TestGenerate_LegacyOpenBaoKeyOnly_CountsAsComplete covers a .credentials
// written before v0.19 that still spells the OpenBao token
// OPENBAO_DEV_ROOT_TOKEN: the set must count as complete (no rotation) and be
// normalised to the current key name on write.
func TestGenerate_LegacyOpenBaoKeyOnly_CountsAsComplete(t *testing.T) {
	outputDir := t.TempDir()
	legacy := strings.Join([]string{
		"POSTGRES_PASSWORD=legacy-pg",
		"KRATOS_SECRETS_COOKIE=legacy-cookie",
		"KRATOS_SECRETS_CIPHER=legacy-cipher",
		"GRAFANA_ADMIN_PASSWORD=legacy-grafana",
		"OPENBAO_DEV_ROOT_TOKEN=legacy-bao",
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(outputDir, ".credentials"), []byte(legacy), 0o600); err != nil {
		t.Fatalf("writing legacy .credentials: %v", err)
	}

	gen := &countingCredentialGenerator{}
	svc := generate.NewServiceWithCredentials(realRenderer(), gen, credentialsadapter.NewStore())
	generateInto(t, svc, outputDir)

	if gen.calls != 0 {
		t.Errorf("credential generator called %d times, want 0 — a legacy-key file is complete", gen.calls)
	}
	got := readCredentialsFile(t, outputDir, ".credentials")
	if got["OPENBAO_ROOT_TOKEN"] != "legacy-bao" {
		t.Errorf("OPENBAO_ROOT_TOKEN = %q, want %q (legacy key must be normalised)",
			got["OPENBAO_ROOT_TOKEN"], "legacy-bao")
	}
	if _, stillThere := got["OPENBAO_DEV_ROOT_TOKEN"]; stillThere {
		t.Error("deprecated OPENBAO_DEV_ROOT_TOKEN must not survive a rewrite")
	}
	if got["POSTGRES_PASSWORD"] != "legacy-pg" {
		t.Errorf("POSTGRES_PASSWORD = %q, want %q", got["POSTGRES_PASSWORD"], "legacy-pg")
	}
}

// TestGenerate_CredentialReadError_AbortsWithoutWriting pins the loud-failure
// rule: any read failure other than "file does not exist" must abort. Falling
// through to generation would silently rotate the credentials, which is the
// defect itself.
func TestGenerate_CredentialReadError_AbortsWithoutWriting(t *testing.T) {
	outputDir := t.TempDir()
	gen := &countingCredentialGenerator{}
	store := &readErrorStore{
		inner:   credentialsadapter.NewStore(),
		readErr: fmt.Errorf("open .credentials: %w", fs.ErrPermission),
	}
	svc := generate.NewServiceWithCredentials(realRenderer(), gen, store)

	err := svc.Generate(context.Background(), minimalConfig().ToGeneratorInput(), outputDir)
	if err == nil {
		t.Fatal("Generate() expected an error when .credentials cannot be read, got nil")
	}
	if !strings.Contains(err.Error(), "reading existing credentials") {
		t.Errorf("Generate() error = %q, want context about reading existing credentials", err)
	}
	if gen.calls != 0 {
		t.Errorf("credential generator called %d times, want 0 — an unreadable file must not trigger rotation", gen.calls)
	}
	if store.writes != 0 {
		t.Errorf("store.Write called %d times, want 0", store.writes)
	}
	if _, statErr := os.Stat(filepath.Join(outputDir, ".env")); statErr == nil {
		t.Error(".env must not be written when credential resolution fails")
	}
}

// TestGenerate_MissingCredentialsFile_IsFirstRunPath confirms that a missing
// .credentials is not an error: it is the first-run path.
func TestGenerate_MissingCredentialsFile_IsFirstRunPath(t *testing.T) {
	outputDir := t.TempDir()
	gen := &countingCredentialGenerator{}
	svc := generate.NewServiceWithCredentials(realRenderer(), gen, credentialsadapter.NewStore())

	generateInto(t, svc, outputDir)

	if gen.calls != 1 {
		t.Errorf("credential generator called %d times, want 1", gen.calls)
	}
	creds, err := credentialsadapter.NewStore().Read(context.Background(), outputDir)
	if err != nil {
		t.Fatalf("Read() after first run: %v", err)
	}
	if !creds.IsComplete() {
		t.Errorf("first run produced an incomplete credential set, missing %v", creds.MissingFields())
	}
}

// TestRotateCredentials_ReplacesAllValues verifies the explicit opt-in: every
// value changes, and the Generate call that follows reuses the rotated set
// rather than rotating again.
func TestRotateCredentials_ReplacesAllValues(t *testing.T) {
	outputDir := t.TempDir()
	gen := &countingCredentialGenerator{}
	svc := generate.NewServiceWithCredentials(realRenderer(), gen, credentialsadapter.NewStore())

	generateInto(t, svc, outputDir)
	before := readCredentialsFile(t, outputDir, ".credentials")

	if err := svc.RotateCredentials(context.Background(), outputDir); err != nil {
		t.Fatalf("RotateCredentials() unexpected error: %v", err)
	}
	generateInto(t, svc, outputDir)

	after := readCredentialsFile(t, outputDir, ".credentials")
	for _, key := range gendomain.RequiredCredentialFields() {
		if after[key] == "" {
			t.Errorf("%s is empty after rotation", key)
		}
		if after[key] == before[key] {
			t.Errorf("%s unchanged after rotation (%q)", key, after[key])
		}
	}
	// One call for the first run, one for the rotation — the Generate that
	// follows rotation must reuse, not rotate again.
	if gen.calls != 2 {
		t.Errorf("credential generator called %d times, want 2 (first run + rotation)", gen.calls)
	}
	env := readCredentialsFile(t, outputDir, ".env")
	for _, key := range gendomain.RequiredCredentialFields() {
		if env[key] != after[key] {
			t.Errorf(".env %s = %q, want the rotated value %q", key, env[key], after[key])
		}
	}
}

// TestRotateCredentials_GeneratorError_LeavesFileIntact pins the "fail before
// writing" rule: a crypto/rand failure must not leave the project without
// credentials that match its volume.
func TestRotateCredentials_GeneratorError_LeavesFileIntact(t *testing.T) {
	outputDir := t.TempDir()
	gen := &countingCredentialGenerator{}
	svc := generate.NewServiceWithCredentials(realRenderer(), gen, credentialsadapter.NewStore())

	generateInto(t, svc, outputDir)
	before := readCredentialsFile(t, outputDir, ".credentials")

	gen.err = errors.New("rand failure")
	err := svc.RotateCredentials(context.Background(), outputDir)
	if err == nil {
		t.Fatal("RotateCredentials() expected an error when the generator fails, got nil")
	}
	if !strings.Contains(err.Error(), "generating fresh credentials") {
		t.Errorf("RotateCredentials() error = %q, want context about generating fresh credentials", err)
	}

	after := readCredentialsFile(t, outputDir, ".credentials")
	for _, key := range gendomain.RequiredCredentialFields() {
		if after[key] != before[key] {
			t.Errorf("%s changed to %q despite a failed rotation (was %q)", key, after[key], before[key])
		}
	}
}

// TestRotateCredentials_NoAdapters_IsAnError guards against a silent no-op
// rotation, which would tell the user their credentials were replaced when
// they were not.
func TestRotateCredentials_NoAdapters_IsAnError(t *testing.T) {
	svc := generate.NewService(realRenderer())

	err := svc.RotateCredentials(context.Background(), t.TempDir())
	if err == nil {
		t.Fatal("RotateCredentials() expected an error without credential adapters, got nil")
	}
	if !errors.Is(err, generate.ErrNoCredentialAdapters) {
		t.Errorf("RotateCredentials() error = %v, want ErrNoCredentialAdapters", err)
	}
}

// TestGenerate_Reuse_PreservesADR009Requirements guards the ADR-009
// requirements that ADR-115 explicitly does NOT change: .credentials stays mode
// 0600 after a reuse run, and .env gains no key beyond the five credential
// values it already carried.
func TestGenerate_Reuse_PreservesADR009Requirements(t *testing.T) {
	outputDir := t.TempDir()
	gen := &countingCredentialGenerator{}
	svc := generate.NewServiceWithCredentials(realRenderer(), gen, credentialsadapter.NewStore())

	generateInto(t, svc, outputDir)
	generateInto(t, svc, outputDir)

	// Requirement 3 — .credentials remains owner-only.
	info, err := os.Stat(filepath.Join(outputDir, ".credentials"))
	if err != nil {
		t.Fatalf("stat .credentials: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf(".credentials mode = %#o after a reuse run, want 0600", perm)
	}

	// Requirement 1 — the reuse path introduces no new secret surface: .env
	// carries exactly the five credential keys and nothing else.
	env := readCredentialsFile(t, outputDir, ".env")
	want := gendomain.RequiredCredentialFields()
	if len(env) != len(want) {
		t.Errorf(".env has %d keys (%v), want exactly %v", len(env), env, want)
	}
	creds := readCredentialsFile(t, outputDir, ".credentials")
	for key, value := range env {
		if creds[key] != value {
			t.Errorf(".env key %q = %q has no matching .credentials value (%q)", key, value, creds[key])
		}
	}

	// Requirement 1 — .env.template still carries no secret values.
	tmpl, err := os.ReadFile(filepath.Join(outputDir, ".env.template"))
	if err != nil {
		t.Fatalf("reading .env.template: %v", err)
	}
	for _, key := range want {
		if strings.Contains(string(tmpl), key+"=") {
			t.Errorf(".env.template contains credential key %q", key)
		}
	}
}
