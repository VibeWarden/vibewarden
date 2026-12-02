//go:build integration

// Package integration — dev_credentials_test.go is the acceptance test for
// #1538 / ADR-115: generated credentials are project state, so a second
// `vibew dev` after an unrelated vibewarden.yaml edit must keep the Kratos
// Postgres password that the kratos-db volume was initialised with.
//
// Before ADR-115 every run wrote fresh random credentials, so the second
// `vibew dev` left kratos-migrate unable to authenticate, stalled compose on
// the service_completed_successfully dependency, and could only be recovered
// with `vibew down -v --yes` — destroying every local identity and session.
//
// Gate: the test skips when the docker daemon is unreachable or the vibew
// binary is not on PATH. Run with:
//
//	go test -tags integration ./test/integration/ -run TestDevCredentials -v
package integration

import (
	"context"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// readGeneratedDotenv parses a dotenv file under <projectDir>/.vibewarden/generated.
func readGeneratedDotenv(t *testing.T, projectDir, name string) map[string]string {
	t.Helper()
	path := filepath.Join(projectDir, ".vibewarden", "generated", name)
	data, err := os.ReadFile(path) //nolint:gosec // test-controlled path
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

// enableKratosAuth appends an auth block selecting Kratos mode, which is what
// brings kratos, kratos-db and kratos-migrate into the generated stack.
func enableKratosAuth(t *testing.T, projectDir string) {
	t.Helper()
	path := filepath.Join(projectDir, "vibewarden.yaml")
	data, err := os.ReadFile(path) //nolint:gosec // test-controlled path
	if err != nil {
		t.Fatalf("reading vibewarden.yaml: %v", err)
	}
	updated := string(data) + "\nauth:\n  mode: kratos\n"
	if err := os.WriteFile(path, []byte(updated), 0o600); err != nil {
		t.Fatalf("writing vibewarden.yaml: %v", err)
	}
}

// appendUnrelatedConfigChange makes a config edit that has nothing to do with
// credentials — the trigger in the original bug report.
func appendUnrelatedConfigChange(t *testing.T, projectDir string) {
	t.Helper()
	path := filepath.Join(projectDir, "vibewarden.yaml")
	data, err := os.ReadFile(path) //nolint:gosec // test-controlled path
	if err != nil {
		t.Fatalf("reading vibewarden.yaml: %v", err)
	}
	updated := string(data) + "\nsecurity_headers:\n  enabled: true\n"
	if err := os.WriteFile(path, []byte(updated), 0o600); err != nil {
		t.Fatalf("writing vibewarden.yaml: %v", err)
	}
}

// TestDevCredentials_StableAcrossRuns is the acceptance test from #1538:
// `vibew dev` → unrelated config edit → `vibew dev` again must leave
// POSTGRES_PASSWORD untouched, kratos-migrate exiting 0, and `vibew doctor`'s
// "Kratos DB credentials" check (shipped by #1436) passing.
func TestDevCredentials_StableAcrossRuns(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH; skipping dev credentials integration test")
	}
	if _, err := exec.LookPath("vibew"); err != nil {
		t.Skip("vibew binary not on PATH; skipping dev credentials integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "version").Run(); err != nil {
		t.Skipf("docker daemon unreachable: %v", err)
	}

	// Stable, DNS-safe project directory name: the compose project name is
	// derived from the basename and t.TempDir() ends in a numeric component.
	workDir := filepath.Join(t.TempDir(), "credsdemo")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatalf("creating project dir: %v", err)
	}

	initCmd := exec.CommandContext(ctx, "vibew", "init",
		"--port", strconv.Itoa(upstreamPort),
		"--non-interactive",
	)
	initCmd.Dir = workDir
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("vibew init: %v\n%s", err, out)
	}

	writeMinimalAppDockerfile(t, workDir, upstreamPort)
	enableKratosAuth(t, workDir)
	// Keep the sidecar off the default 8443 binding so a concurrent stack on
	// the machine does not fail the run with "port is already allocated".
	setSidecarPort(t, workDir, 20000+rand.Intn(20000)) //nolint:gosec // test port selection, not crypto

	// Full teardown regardless of outcome: -v also removes .credentials/.env.
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cleanCancel()
		down := exec.CommandContext(cleanCtx, "vibew", "down", "-v", "--yes")
		down.Dir = workDir
		if out, err := down.CombinedOutput(); err != nil {
			t.Logf("teardown vibew down -v --yes: %v\n%s", err, out)
		}
	})

	// --- first run -------------------------------------------------------
	firstDev := exec.CommandContext(ctx, "vibew", "dev")
	firstDev.Dir = workDir
	if out, err := firstDev.CombinedOutput(); err != nil {
		t.Fatalf("first vibew dev failed: %v\n%s", err, out)
	}

	firstCreds := readGeneratedDotenv(t, workDir, ".credentials")
	if firstCreds["POSTGRES_PASSWORD"] == "" {
		t.Fatal("first run produced an empty POSTGRES_PASSWORD")
	}

	// --- unrelated config change + second run ----------------------------
	appendUnrelatedConfigChange(t, workDir)

	secondDev := exec.CommandContext(ctx, "vibew", "dev")
	secondDev.Dir = workDir
	secondOut, err := secondDev.CombinedOutput()
	if err != nil {
		t.Fatalf("second vibew dev failed after an unrelated config change: %v\n%s", err, secondOut)
	}
	if strings.Contains(string(secondOut), "credential mismatch") {
		t.Fatalf("second vibew dev reported a credential mismatch:\n%s", secondOut)
	}

	// Acceptance 1 — POSTGRES_PASSWORD is unchanged.
	secondCreds := readGeneratedDotenv(t, workDir, ".credentials")
	for _, key := range []string{
		"POSTGRES_PASSWORD",
		"KRATOS_SECRETS_COOKIE",
		"KRATOS_SECRETS_CIPHER",
		"GRAFANA_ADMIN_PASSWORD",
		"OPENBAO_ROOT_TOKEN",
	} {
		if secondCreds[key] != firstCreds[key] {
			t.Errorf("%s changed across runs (%q -> %q); credentials must be reused",
				key, firstCreds[key], secondCreds[key])
		}
	}
	// .env must track .credentials exactly.
	secondEnv := readGeneratedDotenv(t, workDir, ".env")
	if secondEnv["POSTGRES_PASSWORD"] != secondCreds["POSTGRES_PASSWORD"] {
		t.Errorf(".env POSTGRES_PASSWORD = %q, want the .credentials value %q",
			secondEnv["POSTGRES_PASSWORD"], secondCreds["POSTGRES_PASSWORD"])
	}

	// Acceptance 2 — kratos-migrate exited 0 on the second run.
	composeFile := filepath.Join(workDir, ".vibewarden", "generated", "docker-compose.yml")
	psCmd := exec.CommandContext(ctx, "docker", "compose", "-f", composeFile,
		"ps", "--all", "--format", "{{.Service}} {{.ExitCode}}")
	psOut, psErr := psCmd.Output()
	if psErr != nil {
		t.Fatalf("docker compose ps --all: %v", psErr)
	}
	var sawMigrate bool
	for _, line := range strings.Split(string(psOut), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "kratos-migrate" {
			continue
		}
		sawMigrate = true
		if fields[1] != "0" {
			logs, _ := exec.CommandContext(ctx, "docker", "compose", "-f", composeFile, //nolint:errcheck
				"logs", "--tail", "50", "kratos-migrate").CombinedOutput()
			t.Errorf("kratos-migrate exit code = %s, want 0\nlogs:\n%s", fields[1], logs)
		}
	}
	if !sawMigrate {
		t.Error("kratos-migrate container not found; the stack did not include the Kratos services")
	}

	// Acceptance 3 — the #1436 doctor check reports healthy.
	doctorCmd := exec.CommandContext(ctx, "vibew", "doctor")
	doctorCmd.Dir = workDir
	doctorOut, _ := doctorCmd.CombinedOutput() //nolint:errcheck // other checks may fail in CI; only the credential row matters
	report := string(doctorOut)
	if !strings.Contains(report, "Kratos DB credentials") {
		t.Fatalf("vibew doctor did not emit the 'Kratos DB credentials' row:\n%s", report)
	}
	for _, line := range strings.Split(report, "\n") {
		if strings.Contains(line, "Kratos DB credentials") && strings.Contains(line, "FAIL") {
			t.Errorf("vibew doctor reports a credential mismatch after a plain second run:\n%s", line)
		}
	}
}

// TestDevCredentials_DownVolumesDeletesCredentialFiles verifies the other half
// of ADR-115: `vibew down -v` removes the generated credential files together
// with the volumes they unlock, so the next run starts from one consistent
// state. It needs no running stack beyond a generated compose file.
func TestDevCredentials_DownVolumesDeletesCredentialFiles(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH; skipping dev credentials integration test")
	}
	if _, err := exec.LookPath("vibew"); err != nil {
		t.Skip("vibew binary not on PATH; skipping dev credentials integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "version").Run(); err != nil {
		t.Skipf("docker daemon unreachable: %v", err)
	}

	workDir := filepath.Join(t.TempDir(), "credsdown")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatalf("creating project dir: %v", err)
	}

	initCmd := exec.CommandContext(ctx, "vibew", "init",
		"--port", strconv.Itoa(upstreamPort),
		"--non-interactive",
	)
	initCmd.Dir = workDir
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("vibew init: %v\n%s", err, out)
	}

	genCmd := exec.CommandContext(ctx, "vibew", "generate")
	genCmd.Dir = workDir
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Fatalf("vibew generate: %v\n%s", err, out)
	}

	genDir := filepath.Join(workDir, ".vibewarden", "generated")
	for _, name := range []string{".credentials", ".env"} {
		if _, err := os.Stat(filepath.Join(genDir, name)); err != nil {
			t.Fatalf("expected %s after generate: %v", name, err)
		}
	}

	downCmd := exec.CommandContext(ctx, "vibew", "down", "-v", "--yes")
	downCmd.Dir = workDir
	downOut, err := downCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("vibew down -v --yes: %v\n%s", err, downOut)
	}

	for _, name := range []string{".credentials", ".env"} {
		if _, statErr := os.Stat(filepath.Join(genDir, name)); statErr == nil {
			t.Errorf("%s still exists after 'vibew down -v --yes'\noutput:\n%s", name, downOut)
		}
	}
	if !strings.Contains(string(downOut), ".credentials and .env") {
		t.Errorf("down summary must name the deleted files, got:\n%s", downOut)
	}

	// A second `vibew generate` must recreate a complete set.
	regen := exec.CommandContext(ctx, "vibew", "generate")
	regen.Dir = workDir
	if out, regenErr := regen.CombinedOutput(); regenErr != nil {
		t.Fatalf("vibew generate after down -v: %v\n%s", regenErr, out)
	}
	creds := readGeneratedDotenv(t, workDir, ".credentials")
	if creds["POSTGRES_PASSWORD"] == "" {
		t.Error("POSTGRES_PASSWORD is empty after regenerating from a clean state")
	}
}

// TestDevCredentials_RotationRequiresVolumeRemoval covers the rotation half of
// ADR-115 end to end: the sequence the CLI tells the user to run must actually
// work, and the one that cannot work must be refused instead of started.
//
// Phase 1 needs no stack at all — `vibew dev --rotate-credentials` on a Kratos
// project is rejected before any Docker call, with the credentials left
// untouched. Phase 2 runs the documented one-command path and asserts the
// stack comes up with the new password and kratos-migrate exits 0.
func TestDevCredentials_RotationRequiresVolumeRemoval(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH; skipping dev credentials integration test")
	}
	if _, err := exec.LookPath("vibew"); err != nil {
		t.Skip("vibew binary not on PATH; skipping dev credentials integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "version").Run(); err != nil {
		t.Skipf("docker daemon unreachable: %v", err)
	}

	workDir := filepath.Join(t.TempDir(), "credsrotate")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatalf("creating project dir: %v", err)
	}

	initCmd := exec.CommandContext(ctx, "vibew", "init",
		"--port", strconv.Itoa(upstreamPort),
		"--non-interactive",
	)
	initCmd.Dir = workDir
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("vibew init: %v\n%s", err, out)
	}

	writeMinimalAppDockerfile(t, workDir, upstreamPort)
	enableKratosAuth(t, workDir)
	setSidecarPort(t, workDir, 20000+rand.Intn(20000)) //nolint:gosec // test port selection, not crypto

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cleanCancel()
		down := exec.CommandContext(cleanCtx, "vibew", "down", "-v", "--yes")
		down.Dir = workDir
		if out, err := down.CombinedOutput(); err != nil {
			t.Logf("teardown vibew down -v --yes: %v\n%s", err, out)
		}
	})

	// Establish a credential set without starting anything.
	genCmd := exec.CommandContext(ctx, "vibew", "generate")
	genCmd.Dir = workDir
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Fatalf("vibew generate: %v\n%s", err, out)
	}
	before := readGeneratedDotenv(t, workDir, ".credentials")

	// --- phase 1: the unachievable sequence is refused -------------------
	bareRotate := exec.CommandContext(ctx, "vibew", "dev", "--rotate-credentials")
	bareRotate.Dir = workDir
	bareOut, bareErr := bareRotate.CombinedOutput()
	if bareErr == nil {
		t.Fatalf("vibew dev --rotate-credentials must fail on a Kratos project, got success:\n%s", bareOut)
	}
	if !strings.Contains(string(bareOut), "vibew dev --rebuild --volumes --rotate-credentials") {
		t.Errorf("refusal must name the working one-command path, got:\n%s", bareOut)
	}
	afterRefusal := readGeneratedDotenv(t, workDir, ".credentials")
	if afterRefusal["POSTGRES_PASSWORD"] != before["POSTGRES_PASSWORD"] {
		t.Error("a refused rotation must leave .credentials untouched")
	}

	// --- phase 2: the documented one-command path works ------------------
	rotate := exec.CommandContext(ctx, "vibew", "dev",
		"--rebuild", "--volumes", "--rotate-credentials")
	rotate.Dir = workDir
	rotateOut, rotateErr := rotate.CombinedOutput()
	if rotateErr != nil {
		t.Fatalf("vibew dev --rebuild --volumes --rotate-credentials failed: %v\n%s", rotateErr, rotateOut)
	}
	if strings.Contains(string(rotateOut), "credential mismatch") {
		t.Fatalf("the rotation path reported a credential mismatch:\n%s", rotateOut)
	}

	after := readGeneratedDotenv(t, workDir, ".credentials")
	if after["POSTGRES_PASSWORD"] == before["POSTGRES_PASSWORD"] {
		t.Error("POSTGRES_PASSWORD unchanged after --rotate-credentials")
	}
	env := readGeneratedDotenv(t, workDir, ".env")
	if env["POSTGRES_PASSWORD"] != after["POSTGRES_PASSWORD"] {
		t.Errorf(".env POSTGRES_PASSWORD = %q, want the rotated value %q",
			env["POSTGRES_PASSWORD"], after["POSTGRES_PASSWORD"])
	}

	composeFile := filepath.Join(workDir, ".vibewarden", "generated", "docker-compose.yml")
	psOut, psErr := exec.CommandContext(ctx, "docker", "compose", "-f", composeFile,
		"ps", "--all", "--format", "{{.Service}} {{.ExitCode}}").Output()
	if psErr != nil {
		t.Fatalf("docker compose ps --all: %v", psErr)
	}
	for _, line := range strings.Split(string(psOut), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "kratos-migrate" {
			continue
		}
		if fields[1] != "0" {
			logs, _ := exec.CommandContext(ctx, "docker", "compose", "-f", composeFile, //nolint:errcheck
				"logs", "--tail", "50", "kratos-migrate").CombinedOutput()
			t.Errorf("kratos-migrate exit code = %s after the rotation path, want 0\nlogs:\n%s", fields[1], logs)
		}
	}
}
