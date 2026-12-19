//go:build integration

// Package integration — nonroot_upgrade_test.go covers the in-place upgrade of
// a deployment created before the sidecar image dropped root (ADR-117).
//
// Since v0.25.0 the image runs as uid 10001. Docker does not re-apply the
// image directory's ownership to a volume that already has content, so a
// vibewarden-data volume created by v0.24.x stays root-owned and the
// non-root sidecar cannot read the certificates it issued itself. The
// generated compose templates fix that with a one-shot vibewarden-init
// container; this test exercises exactly that sequence end to end.
//
// It deliberately does not pull ghcr.io/vibewarden/vibewarden:v0.24.5 to play
// the "old image" role. The only property that differs is root ownership of
// pre-existing certificate material, which is reproduced here by chowning the
// volume. Pulling a release would pin the test to a version, add a ~50 MB
// network fetch, and need updating every release for no extra coverage.
//
// Prerequisites:
//   - Docker daemon running
//   - vibewarden:local-test image built (make integration does this)
//
// Run:
//
//	go test -tags integration ./test/integration/ -run TestNonRootUpgrade -v
package integration

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	// nonRootUser is the user the published image must run as, as reported by
	// `docker inspect --format '{{.Config.User}}'`.
	nonRootUser = "10001:10001"

	// certStoragePath is where both compose templates mount the cert volume.
	// It is unchanged from the root-era image on purpose: renaming it would
	// make an existing compose file mount the volume at a path the new binary
	// no longer writes to (ADR-117 §2).
	certStoragePath = "/root/.local/share/caddy"

	// nonRootTLSPort is the sidecar's HTTPS listen port in this test.
	nonRootTLSPort = "8443"

	// nonRootDomain is the SNI the self-signed certificate is issued for.
	nonRootDomain = "localhost"
)

// TestNonRootUpgrade_ExistingRootOwnedVolume walks the upgrade path:
//
//  1. the image reports a non-root user to `docker inspect`;
//  2. a fresh stack issues and persists a self-signed certificate;
//  3. the volume is made root-owned, reproducing a v0.24.x deployment;
//  4. started against it with no init step, the sidecar refuses to boot and
//     prints the exact chown — before any certificate issuance;
//  5. the vibewarden-init container's argv fixes the ownership;
//  6. the sidecar then serves the *same* certificate it issued in step 2 — no
//     reissuance, so no ACME traffic and no rate-limit exposure.
func TestNonRootUpgrade_ExistingRootOwnedVolume(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not on PATH; skipping non-root upgrade test")
	}
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer probeCancel()
	if err := exec.CommandContext(probeCtx, "docker", "image", "inspect", sidecarImage).Run(); err != nil {
		t.Skipf("%s image not found; run 'make integration' to build it", sidecarImage)
	}

	ctx := context.Background()

	// -----------------------------------------------------------------------
	// Step 1: the image declares a non-root user, numerically.
	// -----------------------------------------------------------------------
	gotUser := strings.TrimSpace(dockerOutput(t, "image", "inspect", "--format", "{{.Config.User}}", sidecarImage))
	if gotUser != nonRootUser {
		t.Fatalf("image user = %q, want %q — the rest of this test is meaningless without it", gotUser, nonRootUser)
	}

	volumeName := fmt.Sprintf("vibewarden-nonroot-upgrade-%d", time.Now().UnixNano())
	dockerOutput(t, "volume", "create", volumeName)
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "volume", "rm", "-f", volumeName).CombinedOutput(); err != nil {
			t.Logf("warning: removing volume %s: %v (%s)", volumeName, err, out)
		}
	})

	configDir := writeNonRootSidecarConfig(t)

	// -----------------------------------------------------------------------
	// Step 2: fresh volume — the sidecar issues and persists a certificate.
	// -----------------------------------------------------------------------
	fingerprintBefore := startSidecarAndFingerprint(ctx, t, volumeName, configDir, "fresh-volume")
	t.Logf("certificate fingerprint on the fresh volume: %s", fingerprintBefore)

	filesBefore := volumeFileHashes(t, volumeName)
	if len(filesBefore) == 0 {
		t.Fatal("no files in the cert volume after a TLS-enabled start — nothing was persisted, so the upgrade assertion below would be vacuous")
	}

	// -----------------------------------------------------------------------
	// Step 3: reproduce a v0.24.x deployment — root-owned, owner-only.
	// -----------------------------------------------------------------------
	dockerRunAsRoot(t, volumeName, "/bin/chown", "-R", "0:0", "/data")

	// -----------------------------------------------------------------------
	// Step 4: with no init step, startup must fail fast and say what to do.
	// -----------------------------------------------------------------------
	t.Run("preflight_fails_with_remediation_before_issuance", func(t *testing.T) {
		out, err := runSidecarToCompletion(t, volumeName, configDir)
		if err == nil {
			t.Fatalf("sidecar started against a root-owned volume; it must refuse to.\noutput:\n%s", out)
		}
		for _, want := range []string{
			certStoragePath,
			"chown -R 10001:10001 /data",
			"vibewarden-init",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("startup output does not mention %q, so the operator cannot act on it:\n%s", want, out)
			}
		}
		// Nothing may have touched certificate issuance by this point.
		if strings.Contains(strings.ToLower(out), "obtaining certificate") {
			t.Errorf("the sidecar attempted certificate issuance before failing the path check:\n%s", out)
		}
	})

	// -----------------------------------------------------------------------
	// Step 5: the vibewarden-init container, argv for argv as generated.
	// -----------------------------------------------------------------------
	dockerRunAsRoot(t, volumeName, "/bin/chown", "-R", "10001:10001", "/data")

	// -----------------------------------------------------------------------
	// Step 6: the same certificate is served — no reissuance.
	// -----------------------------------------------------------------------
	fingerprintAfter := startSidecarAndFingerprint(ctx, t, volumeName, configDir, "after-init")
	if fingerprintAfter != fingerprintBefore {
		t.Errorf("certificate fingerprint changed across the upgrade: before %s, after %s.\n"+
			"A new certificate means the old one was lost, which against Let's Encrypt is a reissuance "+
			"and counts towards the rate limit.", fingerprintBefore, fingerprintAfter)
	}

	filesAfter := volumeFileHashes(t, volumeName)
	for path, hash := range filesBefore {
		after, ok := filesAfter[path]
		if !ok {
			t.Errorf("%s disappeared from the cert volume across the upgrade", path)
			continue
		}
		if after != hash {
			t.Errorf("%s was rewritten across the upgrade (%s -> %s); existing cert material must be left alone",
				path, hash, after)
		}
	}
}

// writeNonRootSidecarConfig writes a single-site vibewarden.yaml with
// self-signed TLS and returns its directory.
//
// The directory and file are explicitly widened to 0755/0644. t.TempDir()
// creates 0700 directories owned by the test user, which uid 10001 cannot even
// traverse — the same class of failure this issue is about, and the reason
// `vibew init` writes the config 0644 and the YAML editor preserves that.
func writeNonRootSidecarConfig(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	configYAML := fmt.Sprintf(`profile: dev

server:
  host: "0.0.0.0"
  port: %s

upstream:
  host: "127.0.0.1"
  port: 9
  health:
    enabled: false

tls:
  enabled: true
  domain: "%s"
  provider: "self-signed"
  storage_path: "%s"

auth:
  mode: "none"

rate_limit:
  enabled: false
`, nonRootTLSPort, nonRootDomain, certStoragePath)

	path := filepath.Join(dir, "vibewarden.yaml")
	if err := os.WriteFile(path, []byte(configYAML), 0o644); err != nil { // #nosec G306 -- must be readable by uid 10001 in the container
		t.Fatalf("writing vibewarden.yaml: %v", err)
	}
	// WriteFile and TempDir both apply the test process's umask; force the
	// modes the container needs.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("chmod config: %v", err)
	}
	for _, p := range []string{dir, filepath.Dir(dir)} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatalf("chmod %s: %v", p, err)
		}
	}
	return dir
}

// startSidecarAndFingerprint starts the sidecar against the given cert volume,
// completes a TLS handshake, and returns the SHA-256 fingerprint of the leaf
// certificate it served. The container is terminated before returning so the
// volume is quiescent for the caller's assertions.
func startSidecarAndFingerprint(ctx context.Context, t *testing.T, volumeName, configDir, label string) string {
	t.Helper()

	req := testcontainers.ContainerRequest{
		Image:        sidecarImage,
		ExposedPorts: []string{nonRootTLSPort + "/tcp"},
		Cmd:          []string{"serve"},
		WorkingDir:   "/config",
		HostConfigModifier: func(hc *container.HostConfig) {
			hc.Mounts = []mount.Mount{
				{Type: mount.TypeBind, Source: configDir, Target: "/config", ReadOnly: true},
				{Type: mount.TypeVolume, Source: volumeName, Target: certStoragePath},
			}
		},
		WaitingFor: wait.ForListeningPort(nonRootTLSPort + "/tcp").WithStartupTimeout(60 * time.Second),
	}

	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		t.Fatalf("[%s] starting sidecar: %v", label, err)
	}
	defer func() {
		if t.Failed() {
			if logs, logErr := ctr.Logs(ctx); logErr == nil {
				body, _ := io.ReadAll(logs)
				t.Logf("[%s] sidecar logs:\n%s", label, body)
			}
		}
		if termErr := ctr.Terminate(ctx); termErr != nil {
			t.Logf("[%s] warning: terminating sidecar: %v", label, termErr)
		}
	}()

	host, err := ctr.Host(ctx)
	if err != nil {
		t.Fatalf("[%s] getting host: %v", label, err)
	}
	port, err := ctr.MappedPort(ctx, nonRootTLSPort+"/tcp")
	if err != nil {
		t.Fatalf("[%s] getting mapped port: %v", label, err)
	}

	// Caddy finishes provisioning its internal CA slightly after the listener
	// opens; retry briefly rather than racing it.
	var lastErr error
	for i := 0; i < 20; i++ {
		conn, dialErr := tls.Dial("tcp", host+":"+port.Port(), &tls.Config{
			ServerName:         nonRootDomain,
			InsecureSkipVerify: true, //nolint:gosec // self-signed cert under test
		})
		if dialErr != nil {
			lastErr = dialErr
			time.Sleep(500 * time.Millisecond)
			continue
		}
		state := conn.ConnectionState()
		_ = conn.Close()
		if len(state.PeerCertificates) == 0 {
			t.Fatalf("[%s] TLS handshake completed with no peer certificate", label)
		}
		sum := sha256.Sum256(state.PeerCertificates[0].Raw)
		return hex.EncodeToString(sum[:])
	}
	t.Fatalf("[%s] TLS dial never succeeded: %v", label, lastErr)
	return ""
}

// runSidecarToCompletion runs the sidecar in the foreground and returns its
// combined output and exit status. Used for the failure path, where the
// container is expected to exit non-zero rather than start listening.
func runSidecarToCompletion(t *testing.T, volumeName, configDir string) (string, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "docker", "run", "--rm",
		"-v", volumeName+":"+certStoragePath,
		"-v", configDir+":/config:ro",
		"-w", "/config",
		sidecarImage, "serve",
	).CombinedOutput()
	return string(out), err
}

// dockerRunAsRoot runs argv in the sidecar image as uid 0 with the cert volume
// mounted at /data — the same shape as the generated stacks' vibewarden-init
// service, including the empty command that keeps the image's CMD out of the
// argument list.
func dockerRunAsRoot(t *testing.T, volumeName string, argv ...string) {
	t.Helper()

	args := []string{
		"run", "--rm",
		"--user", "0:0",
		"-v", volumeName + ":/data",
		"--entrypoint", argv[0],
		sidecarImage,
	}
	args = append(args, argv[1:]...)

	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// volumeFileHashes returns a map of relative path to SHA-256 for every file in
// the cert volume. It reads as uid 0 so that an owner-only root-owned volume is
// still inspectable.
func volumeFileHashes(t *testing.T, volumeName string) map[string]string {
	t.Helper()

	out, err := exec.Command("docker", "run", "--rm",
		"--user", "0:0",
		"-v", volumeName+":/data",
		"--entrypoint", "/bin/sh",
		sidecarImage,
		"-c", "cd /data && find . -type f -exec sha256sum {} +",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("hashing volume contents: %v\n%s", err, out)
	}

	hashes := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		hashes[fields[1]] = fields[0]
	}
	return hashes
}

// dockerOutput runs a docker command that is expected to succeed and returns
// its combined output.
func dockerOutput(t *testing.T, args ...string) string {
	t.Helper()

	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}
