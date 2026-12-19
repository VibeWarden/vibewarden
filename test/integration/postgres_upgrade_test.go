//go:build integration

// Package integration — postgres_upgrade_test.go covers the PostgreSQL major
// upgrade of a generated stack created before the move to postgres:19-alpine
// (ADR-120, issue #1656).
//
// The acceptance criterion for that upgrade is behavioural, not structural: an
// identity created on the old major must still be able to log in on the new one.
// Row counts are not enough — a restored schema with an unreadable credential
// column would satisfy them and still lock every user out. So this test drives
// the whole documented sequence on real containers:
//
//  1. a stack on the legacy major, migrated by Kratos, with one identity that
//     has a password credential;
//  2. the generated postgres/export.sh, run exactly as the profile-gated
//     kratos-db-export service runs it;
//  3. a fresh cluster on the new major, with the generated postgres/import.sh
//     run exactly as the kratos-db-import service runs it;
//  4. `kratos migrate sql` finding nothing to apply, and a password login
//     through POST /self-service/login returning an active session for the
//     original identity.
//
// Two shape decisions are not negotiable (ADR-120 §Test strategy):
//
//   - Named volumes, never host bind mounts, for the data directories. Docker
//     Desktop's bind mounts ignore container uid, so a uid-70 server writes a
//     root-owned path just fine on macOS and the ownership handling the export
//     script exists for would look unnecessary.
//   - The artifacts under test are the *generated* ones. The test renders a
//     bundle with the real generate service and mounts postgres/export.sh and
//     postgres/import.sh from it. Reimplementing them here would stop testing
//     what ships.
//
// Prerequisites: a reachable Docker daemon. All images are pulled on demand,
// including the legacy PostgreSQL image a fresh stack never pulls.
//
// Run:
//
//	go test -tags integration ./test/integration/ -run TestPostgresUpgrade -v
package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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

// The database identity the generated kratos-db service creates. The scripts
// read POSTGRES_USER/POSTGRES_DB from the environment, so these have to match
// what the compose template sets.
const (
	pgUpgradeUser = "kratos"
	pgUpgradeDB   = "kratos"
)

// pgUpgradeEmail is the identity that has to survive the upgrade.
const pgUpgradeEmail = "upgrade-probe@vibewarden.test"

// Image references are read out of the generated compose file rather than
// restated here, so this test cannot drift from the pins that ship.
var (
	// legacyPostgresImageRe matches the kratos-db-export pin, which is the old
	// major on purpose.
	legacyPostgresImageRe = regexp.MustCompile(`image:\s*(postgres:[^\s#]+)\s*#\s*vibewarden-legacy-pin`)
	// livePostgresImageRe matches any postgres pin; the legacy one is removed
	// from the candidates first.
	livePostgresImageRe = regexp.MustCompile(`image:\s*(postgres:[^\s#]+)`)
	// kratosImageRe matches the Kratos pin.
	kratosImageRe = regexp.MustCompile(`image:\s*(oryd/kratos:\S+)`)
	// hostPortRe matches the host side of `docker port` output.
	hostPortRe = regexp.MustCompile(`127\.0\.0\.1:(\d+)`)
)

// TestPostgresUpgrade_LegacyVolumeToNewMajor walks the upgrade path end to end
// and asserts the one thing that matters: the identity created on the old major
// can still log in with its original password on the new one.
func TestPostgresUpgrade_LegacyVolumeToNewMajor(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	requireDocker(t)

	bundleDir := generateKratosBundle(t)
	liveImage, legacyImage, kratosImage := pgUpgradeImages(t, bundleDir)
	if liveImage == legacyImage {
		t.Fatalf("the generated stack pins %s for both the live server and the exporter; there is no upgrade to test", liveImage)
	}
	t.Logf("upgrading %s -> %s (Kratos %s)", legacyImage, liveImage, kratosImage)

	password := randomPassword(t)
	network := createPGNetwork(t)
	legacyVolume := createPGVolume(t, "legacy")
	storeVolume := createPGVolume(t, "store")
	dumpVolume := createPGVolume(t, "dump")

	// -----------------------------------------------------------------------
	// Step 1: a stack on the legacy major with one password identity in it.
	// The legacy image's PGDATA is /var/lib/postgresql/data — the path the
	// pre-ADR-120 compose template mounted.
	// -----------------------------------------------------------------------
	legacyDB := startPostgres(t, legacyImage, network, legacyVolume+":/var/lib/postgresql/data", "legacy-db")
	if out := runKratosMigrate(t, kratosImage, network, bundleDir); migrateFoundNothingToDo(out) {
		t.Fatalf("kratos migrate sql found nothing to apply on a fresh legacy cluster:\n%s", out)
	}

	legacyKratos := startKratos(t, kratosImage, network, bundleDir, "legacy-kratos")
	identityID := createIdentity(t, legacyKratos, password)
	assertLoginSucceeds(t, legacyKratos, identityID, password, "before the upgrade")

	// Stop everything before exporting: the export script refuses to run while
	// a postmaster may still hold the data directory, and two postmasters on one
	// data directory is the one way this design can corrupt the source.
	dockerOutput(t, "stop", legacyKratos)
	dockerOutput(t, "stop", legacyDB)

	// -----------------------------------------------------------------------
	// Step 2: the generated exporter, mounted exactly as compose mounts it.
	// -----------------------------------------------------------------------
	exportOut := runPGScript(t, legacyImage, bundleDir, "export.sh", []string{
		legacyVolume + ":/legacy",
		dumpVolume + ":/dump",
	}, nil, "")
	if !strings.Contains(exportOut, "wrote /dump/kratos.sql") {
		t.Fatalf("postgres/export.sh did not report a completed dump:\n%s", exportOut)
	}

	// Re-running must be a no-op: the completion marker is what keeps a second
	// `docker compose --profile pg-upgrade run` from re-dumping over a restore
	// that already happened.
	if rerun := runPGScript(t, legacyImage, bundleDir, "export.sh", []string{
		legacyVolume + ":/legacy",
		dumpVolume + ":/dump",
	}, nil, ""); !strings.Contains(rerun, "already complete") {
		t.Errorf("postgres/export.sh re-ran instead of short-circuiting on its marker:\n%s", rerun)
	}

	// -----------------------------------------------------------------------
	// Step 3: a fresh cluster on the new major, then the generated importer.
	// The new image's VOLUME is /var/lib/postgresql, one level above PGDATA.
	// -----------------------------------------------------------------------
	startPostgres(t, liveImage, network, storeVolume+":/var/lib/postgresql", "live-db")

	importOut := runPGScript(t, liveImage, bundleDir, "import.sh", []string{
		legacyVolume + ":/legacy:ro",
		dumpVolume + ":/dump",
	}, []string{
		"PGHOST=" + containerName(t, network, "live-db"),
		"PGPASSWORD=" + pgUpgradePassword,
	}, network)
	if !strings.Contains(importOut, "restore complete") {
		t.Fatalf("postgres/import.sh did not report a completed restore:\n%s", importOut)
	}
	if !strings.Contains(importOut, "row counts match") {
		t.Errorf("postgres/import.sh did not verify the row-count manifest:\n%s", importOut)
	}

	// Re-running must be a no-op, or a restart would try to restore over the
	// live database.
	if rerun := runPGScript(t, liveImage, bundleDir, "import.sh", []string{
		legacyVolume + ":/legacy:ro",
		dumpVolume + ":/dump",
	}, []string{
		"PGHOST=" + containerName(t, network, "live-db"),
		"PGPASSWORD=" + pgUpgradePassword,
	}, network); !strings.Contains(rerun, "already restored") {
		t.Errorf("postgres/import.sh re-ran instead of short-circuiting on its marker:\n%s", rerun)
	}

	// -----------------------------------------------------------------------
	// Step 4: Kratos has nothing to apply, and the original identity logs in.
	// -----------------------------------------------------------------------
	migrateOut := runKratosMigrate(t, kratosImage, network, bundleDir)
	if !migrateFoundNothingToDo(migrateOut) {
		t.Errorf("kratos migrate sql did not find the restored schema current; it reported:\n%s", migrateOut)
	}

	upgradedKratos := startKratos(t, kratosImage, network, bundleDir, "live-kratos")
	assertLoginSucceeds(t, upgradedKratos, identityID, password, "after the upgrade")
}

// pgUpgradePassword is the database password used throughout. The scripts never
// see it on the export side (they go over a unix socket) and read it from
// PGPASSWORD on the import side, exactly as the compose services do.
const pgUpgradePassword = "upgrade-test-password"

// generateKratosBundle renders a bundle whose generated stack owns its
// PostgreSQL container, using the real generate service, and returns its
// directory.
//
// The directories are widened to 0755 and the kratos/ config files to 0644:
// t.TempDir() is 0700 and owned by the test user, which the uid-70 server in the
// container cannot even traverse when the bundle is bind-mounted.
//
// postgres/export.sh and postgres/import.sh are deliberately left at whatever
// mode the generator wrote. Widening them here is what let a 0750 generator mode
// ship: the test passed while the real bundle made `docker compose --profile
// pg-upgrade run --rm kratos-db-export` exit before producing a dump, because
// the script re-execs itself as uid 70 and could not read itself.
func generateKratosBundle(t *testing.T) string {
	t.Helper()

	cfg := &config.Config{
		Server:   config.ServerConfig{Host: "127.0.0.1", Port: 8080},
		Upstream: config.UpstreamConfig{Host: "127.0.0.1", Port: 3000},
		Kratos: config.KratosConfig{
			PublicURL: "http://localhost:4433",
			AdminURL:  "http://localhost:4434",
			SMTP:      config.KratosSMTPConfig{Host: "localhost", Port: 1025, From: "no-reply@vibewarden.local"},
		},
		Auth: config.AuthConfig{
			Mode:           config.AuthModeKratos,
			IdentitySchema: "email_password",
		},
	}

	dir := t.TempDir()
	svc := generate.NewService(templateadapter.NewRenderer(configtemplates.FS))
	if err := svc.Generate(context.Background(), cfg.ToGeneratorInput(), dir); err != nil {
		t.Fatalf("generating bundle: %v", err)
	}

	for _, p := range []string{filepath.Dir(dir), dir, filepath.Join(dir, "postgres"), filepath.Join(dir, "kratos")} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatalf("chmod %s: %v", p, err)
		}
	}
	// The generator does not chmod the kratos/ files, so they inherit 0600 from
	// the umask and need widening for the uid-70 container user.
	for _, rel := range []string{
		filepath.Join("kratos", "kratos.yml"),
		filepath.Join("kratos", "identity.schema.json"),
	} {
		path := filepath.Join(dir, rel)
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("generated bundle is missing %s: %v", rel, err)
		}
		if err := os.Chmod(path, 0o644); err != nil { // #nosec G302 -- must be readable by the unprivileged container user
			t.Fatalf("chmod %s: %v", path, err)
		}
	}
	// The upgrade scripts keep the generator's mode: this test is the only
	// place that proves the shipped mode is one uid 70 can actually execute.
	for _, rel := range []string{
		filepath.Join("postgres", "export.sh"),
		filepath.Join("postgres", "import.sh"),
	} {
		path := filepath.Join(dir, rel)
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("generated bundle is missing %s: %v", rel, err)
		}
	}
	return dir
}

// pgUpgradeImages returns the live PostgreSQL pin, the legacy exporter pin and
// the Kratos pin from the generated compose file. Reading them keeps this test
// off the pin-drift treadmill: the template is the single source of each
// version.
func pgUpgradeImages(t *testing.T, bundleDir string) (live, legacy, kratos string) {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(bundleDir, "docker-compose.yml"))
	if err != nil {
		t.Fatalf("reading generated docker-compose.yml: %v", err)
	}

	legacyMatch := legacyPostgresImageRe.FindSubmatch(data)
	if legacyMatch == nil {
		t.Fatalf("generated docker-compose.yml has no vibewarden-legacy-pin postgres image; the upgrade path is not there to test")
	}
	legacy = string(legacyMatch[1])

	for _, m := range livePostgresImageRe.FindAllSubmatch(data, -1) {
		if string(m[1]) != legacy {
			live = string(m[1])
			break
		}
	}
	if live == "" {
		t.Fatalf("generated docker-compose.yml pins no live postgres image besides the legacy %s", legacy)
	}

	kratosMatch := kratosImageRe.FindSubmatch(data)
	if kratosMatch == nil {
		t.Fatalf("generated docker-compose.yml pins no oryd/kratos image")
	}
	return live, legacy, string(kratosMatch[1])
}

// startPostgres boots image with mount (a `<volume>:<path>` spec) on network,
// publishes nothing, and blocks until the server answers pg_isready over TCP.
// The container name is derived from label so other containers can reach it by
// network alias.
//
// Over TCP, deliberately, and not over the unix socket: this helper stands in
// for the generated stack's `kratos-db` healthcheck, and readiness has to mean
// the same thing here as it does there. On the first boot of an empty data
// directory — which is every run of the upgrade path — the official entrypoint
// runs initdb and then a temporary server with `listen_addresses=”` for its
// init scripts. A socket probe answers "accepting connections" during that
// window while every TCP client is refused, so a socket-based wait here would
// hand a not-yet-listening server to postgres/import.sh.
func startPostgres(t *testing.T, image, network, mount, label string) string {
	t.Helper()

	name := containerName(t, network, label)
	registerContainerCleanup(t, name)
	dockerOutput(t, "run", "-d", "--name", name,
		"--network", network,
		"--network-alias", label,
		"-e", "POSTGRES_USER="+pgUpgradeUser,
		"-e", "POSTGRES_DB="+pgUpgradeDB,
		"-e", "POSTGRES_PASSWORD="+pgUpgradePassword,
		"-v", mount,
		image,
	)

	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		out, err := exec.Command("docker", "exec", name, //nolint:gosec // container name is generated by this test
			"pg_isready", "-h", "127.0.0.1", "-p", "5432", "-U", pgUpgradeUser, "-d", pgUpgradeDB).CombinedOutput()
		if err == nil && strings.Contains(string(out), "accepting connections") {
			return name
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("PostgreSQL in %s never became ready; logs:\n%s", name, dockerOutput(t, "logs", name))
	return ""
}

// runPGScript runs one of the generated postgres/ scripts the way its compose
// service does: as root, with the image's entrypoint replaced by /bin/sh and
// `command: []` equivalent argv. extraEnv entries are `KEY=value`; network may
// be empty for the export side, which needs none.
func runPGScript(t *testing.T, image, bundleDir, script string, mounts, extraEnv []string, network string) string {
	t.Helper()

	args := []string{"run", "--rm", "--user", "0:0"}
	if network != "" {
		args = append(args, "--network", network)
	}
	args = append(args,
		"-e", "POSTGRES_USER="+pgUpgradeUser,
		"-e", "POSTGRES_DB="+pgUpgradeDB,
	)
	for _, env := range extraEnv {
		args = append(args, "-e", env)
	}
	for _, m := range mounts {
		args = append(args, "-v", m)
	}
	args = append(args,
		"-v", filepath.Join(bundleDir, "postgres", script)+":/postgres/"+script+":ro",
		"--entrypoint", "/bin/sh",
		image, "/postgres/"+script,
	)
	return dockerOutput(t, args...)
}

// runKratosMigrate runs `kratos migrate sql -e --yes` against the live database
// on the network and returns its combined output.
func runKratosMigrate(t *testing.T, image, network, bundleDir string) string {
	t.Helper()

	return dockerOutput(t, "run", "--rm",
		"--network", network,
		"-e", "DSN="+kratosDSN(t, network),
		"-v", filepath.Join(bundleDir, "kratos")+":/etc/kratos:ro",
		image, "migrate", "sql", "-e", "--yes",
	)
}

// migrateFoundNothingToDo reports whether `kratos migrate sql` decided the
// schema was already current. That is the expected outcome against a restored
// database and a failure against a freshly initialised one.
func migrateFoundNothingToDo(out string) bool {
	return strings.Contains(out, "already up to date") || strings.Contains(out, "nothing to apply")
}

// startKratos boots Kratos against the live database with the generated config,
// publishes its public and admin ports on the loopback interface, and blocks
// until it reports ready. It returns the container name.
func startKratos(t *testing.T, image, network, bundleDir, label string) string {
	t.Helper()

	name := containerName(t, network, label)
	registerContainerCleanup(t, name)
	dockerOutput(t, "run", "-d", "--name", name,
		"--network", network,
		"-p", "127.0.0.1::4433",
		"-p", "127.0.0.1::4434",
		"-e", "DSN="+kratosDSN(t, network),
		// Kratos requires a 32-byte cipher secret; the generated kratos.yml
		// carries placeholders that the compose env vars override.
		"-e", "SECRETS_COOKIE=vibewarden-upgrade-test-cookie!!",
		"-e", "SECRETS_CIPHER=vibewarden-upgrade-test-cipher!!",
		"-v", filepath.Join(bundleDir, "kratos")+":/etc/kratos:ro",
		image, "serve", "--config", "/etc/kratos/kratos.yml", "--dev",
	)

	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := httpGet(kratosURL(t, name, "4433") + "/health/ready")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return name
			}
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("Kratos in %s never became ready; logs:\n%s", name, dockerOutput(t, "logs", name))
	return ""
}

// kratosDSN returns the DSN Kratos uses to reach the live database container on
// network. The hostname is the network alias, not the container name, so the
// same DSN works before and after the upgrade.
func kratosDSN(t *testing.T, network string) string {
	t.Helper()

	host := "legacy-db"
	if hasContainerAlias(t, network, "live-db") {
		host = "live-db"
	}
	return fmt.Sprintf("postgres://%s:%s@%s:5432/%s?sslmode=disable",
		pgUpgradeUser, pgUpgradePassword, host, pgUpgradeDB)
}

// hasContainerAlias reports whether a running container carries the given
// network alias on network. This is how the DSN follows the upgrade from the
// legacy cluster to the live one without the test having to thread it through
// every call.
func hasContainerAlias(t *testing.T, network, alias string) bool {
	t.Helper()

	name := containerName(t, network, alias)
	out, err := exec.Command("docker", "inspect", "-f", "{{.State.Running}}", name).CombinedOutput() //nolint:gosec // name is generated by this test
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// kratosURL returns the loopback URL of a published Kratos port.
func kratosURL(t *testing.T, container, port string) string {
	t.Helper()

	out := dockerOutput(t, "port", container, port+"/tcp")
	m := hostPortRe.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no published host port for %s/%s: %s", container, port, out)
	}
	return "http://127.0.0.1:" + m[1]
}

// createIdentity creates an identity with a password credential through the
// admin API and returns its id. A password credential is what makes the test
// behavioural: it is stored hashed in the identity_credentials table, and it is
// the column a bad dump/restore would quietly break.
func createIdentity(t *testing.T, kratosContainer, password string) string {
	t.Helper()

	body := map[string]any{
		"schema_id": "default",
		"traits":    map[string]any{"email": pgUpgradeEmail},
		"credentials": map[string]any{
			"password": map[string]any{"config": map[string]any{"password": password}},
		},
	}
	var created struct {
		ID string `json:"id"`
	}
	postJSON(t, kratosURL(t, kratosContainer, "4434")+"/admin/identities", body, http.StatusCreated, &created)
	if created.ID == "" {
		t.Fatal("admin API returned no identity id")
	}
	return created.ID
}

// assertLoginSucceeds drives an API login flow and asserts that it returns an
// active session for identityID. This is the acceptance criterion of #1656: not
// that the rows are there, but that the user can still get in.
func assertLoginSucceeds(t *testing.T, kratosContainer, identityID, password, when string) {
	t.Helper()

	base := kratosURL(t, kratosContainer, "4433")

	var flow struct {
		ID string `json:"id"`
	}
	getJSON(t, base+"/self-service/login/api", &flow)
	if flow.ID == "" {
		t.Fatalf("login flow %s has no id", when)
	}

	var result struct {
		Session struct {
			Active   bool `json:"active"`
			Identity struct {
				ID string `json:"id"`
			} `json:"identity"`
		} `json:"session"`
	}
	postJSON(t, base+"/self-service/login?flow="+flow.ID, map[string]any{
		"method":     "password",
		"identifier": pgUpgradeEmail,
		"password":   password,
	}, http.StatusOK, &result)

	if !result.Session.Active {
		t.Fatalf("login %s did not return an active session", when)
	}
	if result.Session.Identity.ID != identityID {
		t.Errorf("login %s returned identity %q, want %q", when, result.Session.Identity.ID, identityID)
	}
}

// httpGet performs a context-carrying GET against a loopback URL built by this
// test and returns the response.
func httpGet(url string) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("building GET %s: %w", url, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	return resp, nil
}

// getJSON performs a GET and decodes a JSON body, failing the test on anything
// other than 200.
func getJSON(t *testing.T, url string, out any) {
	t.Helper()

	resp, err := httpGet(url)
	if err != nil {
		t.Fatalf("%v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d", url, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("decoding %s: %v", url, err)
	}
}

// postJSON performs a JSON POST and decodes the response, failing the test when
// the status differs from want.
func postJSON(t *testing.T, url string, body any, want int, out any) {
	t.Helper()

	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshalling request to %s: %v", url, err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("building request to %s: %v", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != want {
		detail, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST %s: status %d, want %d\nbody: %s", url, resp.StatusCode, want, detail)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("decoding %s: %v", url, err)
		}
	}
}

// randomPassword returns a password that cannot collide with the identifier and
// is long enough for Kratos's default policy.
func randomPassword(t *testing.T) string {
	t.Helper()

	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("generating a password: %v", err)
	}
	return "Vw-" + hex.EncodeToString(buf)
}

// containerName derives a deterministic, run-unique container name from the
// network name, so that helpers can address a container by label alone.
func containerName(t *testing.T, network, label string) string {
	t.Helper()

	return network + "-" + label
}

// registerContainerCleanup removes the container when the test ends.
func registerContainerCleanup(t *testing.T, name string) {
	t.Helper()

	t.Cleanup(func() {
		if out, err := exec.Command("docker", "rm", "-f", name).CombinedOutput(); err != nil { //nolint:gosec // name is generated by this test
			t.Logf("warning: removing container %s: %v (%s)", name, err, out)
		}
	})
}

// createPGNetwork creates a user-defined bridge network, so that Kratos and the
// scripts can reach the database by name, and registers its removal.
func createPGNetwork(t *testing.T) string {
	t.Helper()

	name := fmt.Sprintf("vibewarden-pgupgrade-%d", time.Now().UnixNano())
	dockerOutput(t, "network", "create", name)
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "network", "rm", name).CombinedOutput(); err != nil { //nolint:gosec // name is generated by this test
			t.Logf("warning: removing network %s: %v (%s)", name, err, out)
		}
	})
	return name
}

// createPGVolume creates a named volume and registers its removal. Named
// volumes, not bind mounts: Docker Desktop's bind mounts ignore container uid,
// so the ownership handling in export.sh would look unnecessary on a bind
// mount and the test would not cover it.
func createPGVolume(t *testing.T, label string) string {
	t.Helper()

	name := fmt.Sprintf("vibewarden-pgupgrade-%s-%d", label, time.Now().UnixNano())
	dockerOutput(t, "volume", "create", name)
	t.Cleanup(func() {
		if out, err := exec.Command("docker", "volume", "rm", "-f", name).CombinedOutput(); err != nil { //nolint:gosec // name is generated by this test
			t.Logf("warning: removing volume %s: %v (%s)", name, err, out)
		}
	})
	return name
}
