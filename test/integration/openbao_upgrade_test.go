//go:build integration

// Package integration — openbao_upgrade_test.go covers the in-place upgrade of
// a generated prod stack created before OpenBao moved off the `file` storage
// backend (ADR-119, issue #1655).
//
// OpenBao 2.7.0 removed `file` outright: a server started against the config
// VibeWarden used to generate exits with "unknown storage type file". The
// generated stack now declares `pebbledb` and ships a one-shot root
// openbao-init service that migrates the legacy data into it and hands the new
// volume to the openbao user. This test drives that sequence on real
// containers and asserts the behaviour that matters — a secret written under
// 2.5.5 is still readable afterwards, with the same unseal key.
//
// Two shape decisions are not negotiable (ADR-119 §Test strategy):
//
//   - Named volumes, never host bind mounts, for the storage paths. Docker
//     Desktop's bind mounts ignore uid, so a uid-100 container writes a
//     root-owned path just fine on macOS and an ownership assertion would pass
//     with or without the fix. In a named volume it correctly fails.
//   - The artifacts under test are the *generated* ones. The test renders a
//     prod bundle with the real generate service and mounts openbao/init.sh,
//     openbao/migrate.hcl and openbao/config.hcl from it. Reimplementing them
//     here would stop testing what ships.
//
// Prerequisites: a reachable Docker daemon. Both OpenBao images are pulled on
// demand.
//
// Run:
//
//	go test -tags integration ./test/integration/ -run TestOpenBaoUpgrade -v
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	templateadapter "github.com/vibewarden/vibewarden/internal/adapters/template"
	"github.com/vibewarden/vibewarden/internal/app/generate"
	"github.com/vibewarden/vibewarden/internal/config"
	configtemplates "github.com/vibewarden/vibewarden/internal/config/templates"
)

// legacyOpenBaoImage is the version the generated stack was pinned to before
// ADR-119, and the version a stack being upgraded is coming from. It is frozen
// on purpose: it describes history, not the current pin, so the image-pin drift
// guard must not move it.
const legacyOpenBaoImage = "quay.io/openbao/openbao:2.5.5"

// legacyOpenBaoConfig is the openbao/config.hcl the generator emitted before
// ADR-119. Frozen for the same reason as legacyOpenBaoImage: it is the input
// the migration has to cope with, so it cannot be read from the templates.
const legacyOpenBaoConfig = `storage "file" {
  path = "/openbao/file"
}

listener "tcp" {
  address     = "0.0.0.0:8200"
  tls_disable = 1
}

api_addr = "http://openbao:8200"
`

// openBaoSecretPath and openBaoSecretValue are the KV v2 secret written under
// the old image and read back under the new one.
const (
	openBaoSecretPath  = "secret/app/db"
	openBaoSecretValue = "pre-migration-password"
)

// composeOpenBaoImageRe captures the OpenBao pin from a generated compose file,
// so that this test tracks the template pin instead of duplicating it as a
// fourth, unguarded pin site.
var composeOpenBaoImageRe = regexp.MustCompile(`image:\s*(quay\.io/openbao/openbao:\S+)`)

// TestOpenBaoUpgrade_FileBackendToPebbleDB walks the upgrade path:
//
//  1. a stack on 2.5.5 with the `file` backend is initialized, unsealed and
//     seeded with a secret;
//  2. the current image, pointed at a fresh pebbledb volume with no init
//     service, refuses to open the store — the reason openbao-init exists;
//  3. the generated openbao/init.sh migrates the legacy data and fixes the
//     ownership;
//  4. the current image boots on pebbledb as its default (uid 100) user,
//     unseals with the *same* key, and returns the original secret.
func TestOpenBaoUpgrade_FileBackendToPebbleDB(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	requireDocker(t)

	bundleDir := generateProdOpenBaoBundle(t)
	currentImage := openBaoImageFromCompose(t, bundleDir)
	if currentImage == legacyOpenBaoImage {
		t.Fatalf("the generated stack still pins %s; there is no upgrade to test", currentImage)
	}
	t.Logf("upgrading %s -> %s", legacyOpenBaoImage, currentImage)

	legacyVolume := createOpenBaoVolume(t, "legacy")
	storeVolume := createOpenBaoVolume(t, "store")

	// -----------------------------------------------------------------------
	// Step 1: a pre-ADR-119 stack with a secret in it.
	// -----------------------------------------------------------------------
	unsealKey, rootToken := seedLegacyOpenBao(t, legacyVolume)

	// -----------------------------------------------------------------------
	// Step 2: without openbao-init, the server cannot open a fresh store. This
	// is what makes the init service mandatory rather than a nicety: Docker
	// creates a volume at /openbao/data root-owned, because that path does not
	// exist in the image, and the image entrypoint only chowns config, logs and
	// file.
	// -----------------------------------------------------------------------
	t.Run("server_without_init_service_cannot_open_the_store", func(t *testing.T) {
		freshVolume := createOpenBaoVolume(t, "noinit")
		out, err := runOpenBaoServerToCompletion(t, currentImage, freshVolume, bundleDir)
		if err == nil {
			t.Fatalf("the server started against a root-owned pebbledb volume; it must not.\noutput:\n%s", out)
		}
		if !strings.Contains(out, "permission denied") {
			t.Errorf("expected a permission failure on the store, got:\n%s", out)
		}
	})

	// -----------------------------------------------------------------------
	// Step 3: the generated init script, mounted exactly as compose mounts it.
	// -----------------------------------------------------------------------
	initOut := runOpenBaoInit(t, currentImage, bundleDir, legacyVolume, storeVolume)
	if !strings.Contains(initOut, "All of the keys have been migrated") {
		t.Fatalf("openbao/init.sh did not report a completed migration:\n%s", initOut)
	}

	// Re-running must be a no-op: the marker file is what keeps a restart from
	// copying stale legacy keys over a live store.
	rerunOut := runOpenBaoInit(t, currentImage, bundleDir, legacyVolume, storeVolume)
	if strings.Contains(rerunOut, "All of the keys have been migrated") {
		t.Errorf("openbao/init.sh migrated a second time; the marker guard is not working:\n%s", rerunOut)
	}

	// -----------------------------------------------------------------------
	// Step 4: the secret survives, under the new image and the same key.
	// -----------------------------------------------------------------------
	container := startOpenBaoServer(t, currentImage, storeVolume, bundleDir, "upgraded")

	if logs := dockerOutput(t, "logs", container); !strings.Contains(logs, "Storage: pebbledb") {
		t.Errorf("upgraded server does not report the pebbledb backend:\n%s", logs)
	}

	baoExec(t, container, rootToken, "operator", "unseal", unsealKey)
	if status := baoExec(t, container, rootToken, "status"); !strings.Contains(status, "Sealed          false") {
		t.Fatalf("server is still sealed after unsealing with the pre-migration key:\n%s", status)
	}

	got := strings.TrimSpace(baoExec(t, container, rootToken, "kv", "get", "-field=password", openBaoSecretPath))
	if got != openBaoSecretValue {
		t.Errorf("%s = %q after the migration, want %q — the secret did not survive",
			openBaoSecretPath, got, openBaoSecretValue)
	}
}

// generateProdOpenBaoBundle renders a prod-profile bundle with the OpenBao
// store using the real generate service, and returns its directory.
//
// The directory and files are widened to 0755/0644: t.TempDir() is 0700 and
// owned by the test user, which the uid-100 server in the container cannot even
// traverse when the bundle is bind-mounted.
func generateProdOpenBaoBundle(t *testing.T) string {
	t.Helper()

	cfg := &config.Config{
		Profile:  "prod",
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Secrets: config.SecretsConfig{
			Enabled: true,
			Store:   "openbao",
			OpenBao: config.SecretsOpenBaoConfig{MountPath: "secret"},
		},
	}

	dir := t.TempDir()
	svc := generate.NewService(templateadapter.NewRenderer(configtemplates.FS))
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), dir); err != nil {
		t.Fatalf("generating prod bundle: %v", err)
	}

	for _, p := range []string{filepath.Dir(dir), dir, filepath.Join(dir, "openbao")} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatalf("chmod %s: %v", p, err)
		}
	}
	for _, name := range []string{"config.hcl", "migrate.hcl", "init.sh"} {
		path := filepath.Join(dir, "openbao", name)
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("generated bundle is missing openbao/%s: %v", name, err)
		}
		if err := os.Chmod(path, 0o644); err != nil { // #nosec G302 -- must be readable by uid 100 in the container
			t.Fatalf("chmod %s: %v", path, err)
		}
	}
	return dir
}

// openBaoImageFromCompose returns the OpenBao image the generated compose file
// pins. Reading it keeps this test off the pin-drift treadmill: the template is
// the single source of the current version.
func openBaoImageFromCompose(t *testing.T, bundleDir string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(bundleDir, "docker-compose.yml"))
	if err != nil {
		t.Fatalf("reading generated docker-compose.yml: %v", err)
	}
	m := composeOpenBaoImageRe.FindSubmatch(data)
	if m == nil {
		t.Fatalf("generated docker-compose.yml pins no quay.io/openbao/openbao image")
	}
	return string(m[1])
}

// seedLegacyOpenBao boots the pre-upgrade image against the legacy volume with
// the pre-upgrade `file` config, initializes and unseals it, enables KV v2 and
// writes one secret. It returns the unseal key and root token, which must stay
// valid across the migration — the copy happens below the barrier, so no
// re-keying is involved.
func seedLegacyOpenBao(t *testing.T, legacyVolume string) (unsealKey, rootToken string) {
	t.Helper()

	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.hcl")
	if err := os.WriteFile(configPath, []byte(legacyOpenBaoConfig), 0o644); err != nil { // #nosec G306 -- must be readable by uid 100 in the container
		t.Fatalf("writing legacy config.hcl: %v", err)
	}
	for _, p := range []string{filepath.Dir(configDir), configDir} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatalf("chmod %s: %v", p, err)
		}
	}
	if err := os.Chmod(configPath, 0o644); err != nil {
		t.Fatalf("chmod legacy config.hcl: %v", err)
	}

	name := openBaoContainerName(t, "legacy")
	dockerOutput(t, "run", "-d", "--name", name,
		"--cap-add", "IPC_LOCK",
		"-v", legacyVolume+":/openbao/file",
		"-v", configPath+":/openbao/config/config.hcl:ro",
		legacyOpenBaoImage,
		"server", "-config=/openbao/config/config.hcl",
	)
	waitForOpenBaoAPI(t, name)

	var initResult struct {
		UnsealKeysB64 []string `json:"unseal_keys_b64"`
		RootToken     string   `json:"root_token"`
	}
	raw := baoExec(t, name, "", "operator", "init", "-key-shares=1", "-key-threshold=1", "-format=json")
	if err := json.Unmarshal([]byte(raw), &initResult); err != nil {
		t.Fatalf("parsing `bao operator init -format=json` output: %v\n%s", err, raw)
	}
	if len(initResult.UnsealKeysB64) == 0 || initResult.RootToken == "" {
		t.Fatalf("`bao operator init` returned no unseal key or root token:\n%s", raw)
	}
	unsealKey, rootToken = initResult.UnsealKeysB64[0], initResult.RootToken

	baoExec(t, name, "", "operator", "unseal", unsealKey)
	baoExec(t, name, rootToken, "secrets", "enable", "-path=secret", "-version=2", "kv")
	baoExec(t, name, rootToken, "kv", "put", openBaoSecretPath, "password="+openBaoSecretValue)

	// Stop before migrating: `bao operator migrate` is an offline operation,
	// which is why compose gates openbao on openbao-init completing.
	dockerOutput(t, "stop", name)
	return unsealKey, rootToken
}

// runOpenBaoInit runs the generated openbao/init.sh with the same user, mounts
// and entrypoint the generated openbao-init service uses, and returns its
// combined output.
func runOpenBaoInit(t *testing.T, image, bundleDir, legacyVolume, storeVolume string) string {
	t.Helper()

	return dockerOutput(t, "run", "--rm",
		"--user", "0:0",
		"-v", legacyVolume+":/openbao/file",
		"-v", storeVolume+":/openbao/data",
		"-v", filepath.Join(bundleDir, "openbao", "init.sh")+":/openbao/init.sh:ro",
		"-v", filepath.Join(bundleDir, "openbao", "migrate.hcl")+":/openbao/migrate.hcl:ro",
		"--entrypoint", "/bin/sh",
		image, "/openbao/init.sh",
	)
}

// startOpenBaoServer boots image against storeVolume with the generated
// config.hcl, as the image's own (non-root) user, and returns the container
// name. The container is removed on cleanup.
func startOpenBaoServer(t *testing.T, image, storeVolume, bundleDir, label string) string {
	t.Helper()

	name := openBaoContainerName(t, label)
	dockerOutput(t, "run", "-d", "--name", name,
		"--cap-add", "IPC_LOCK",
		"-v", storeVolume+":/openbao/data",
		"-v", filepath.Join(bundleDir, "openbao", "config.hcl")+":/openbao/config/config.hcl:ro",
		image,
		"server", "-config=/openbao/config/config.hcl",
	)
	waitForOpenBaoAPI(t, name)
	return name
}

// runOpenBaoServerToCompletion runs the server in the foreground and returns
// its combined output and exit status. Used for the failure path, where the
// container must exit non-zero instead of serving.
func runOpenBaoServerToCompletion(t *testing.T, image, storeVolume, bundleDir string) (string, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "docker", "run", "--rm",
		"--cap-add", "IPC_LOCK",
		"-v", storeVolume+":/openbao/data",
		"-v", filepath.Join(bundleDir, "openbao", "config.hcl")+":/openbao/config/config.hcl:ro",
		image,
		"server", "-config=/openbao/config/config.hcl",
	).CombinedOutput()
	return string(out), err
}

// baoExec runs a `bao` subcommand inside a running OpenBao container and
// returns its stdout only — `bao operator init -format=json` is parsed as JSON,
// and the server writes log lines to stderr. An empty token means the command
// needs no authentication (init, unseal, status).
func baoExec(t *testing.T, container, token string, args ...string) string {
	t.Helper()

	full := []string{"exec", "-e", "BAO_ADDR=http://127.0.0.1:8200"}
	if token != "" {
		full = append(full, "-e", "BAO_TOKEN="+token)
	}
	full = append(full, container, "bao")
	full = append(full, args...)

	cmd := exec.Command("docker", full...) //nolint:gosec // arguments are generated by this test
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("bao %s: %v\nstdout:\n%s\nstderr:\n%s",
			strings.Join(args, " "), err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

// waitForOpenBaoAPI blocks until the server answers `bao status`. A sealed
// server exits 2 there, so the wait keys on the output rather than the exit
// code — the same distinction ADR-104 made the compose healthcheck use the HTTP
// API for.
func waitForOpenBaoAPI(t *testing.T, container string) {
	t.Helper()

	deadline := time.Now().Add(60 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		out, _ := exec.Command("docker", "exec", //nolint:gosec // container name is generated by this test
			"-e", "BAO_ADDR=http://127.0.0.1:8200", container, "bao", "status").CombinedOutput()
		last = string(out)
		if strings.Contains(last, "Sealed") || strings.Contains(last, "Initialized") {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("OpenBao in %s never answered `bao status`; last output:\n%s\ncontainer logs:\n%s",
		container, last, dockerOutput(t, "logs", container))
}

// openBaoContainerName returns a unique container name and registers its
// removal.
func openBaoContainerName(t *testing.T, label string) string {
	t.Helper()

	name := fmt.Sprintf("vibewarden-openbao-%s-%d", label, time.Now().UnixNano())
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "rm", "-f", name).CombinedOutput(); err != nil {
			t.Logf("warning: removing container %s: %v (%s)", name, err, out)
		}
	})
	return name
}

// createOpenBaoVolume creates a named volume and registers its removal. Named
// volumes, not bind mounts: Docker Desktop's bind mounts ignore uid, so an
// ownership assertion on a bind mount passes on macOS whether or not the fix is
// in place.
func createOpenBaoVolume(t *testing.T, label string) string {
	t.Helper()

	name := fmt.Sprintf("vibewarden-openbao-%s-%d", label, time.Now().UnixNano())
	dockerOutput(t, "volume", "create", name)
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "volume", "rm", "-f", name).CombinedOutput(); err != nil {
			t.Logf("warning: removing volume %s: %v (%s)", name, err, out)
		}
	})
	return name
}

// requireDocker skips the test when no Docker daemon is reachable.
func requireDocker(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH; skipping OpenBao upgrade test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "version").Run(); err != nil {
		t.Skipf("docker daemon unreachable: %v", err)
	}
}
