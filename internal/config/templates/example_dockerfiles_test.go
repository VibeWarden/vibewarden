package templates_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/vibewarden/vibewarden/internal/config/templates"
)

// examplesRoot points at the repo's examples/ tree. Go runs tests with the
// package directory as the working directory, so the path is relative to
// internal/config/templates — same rule as devComposePath.
const examplesRoot = "../../../examples"

// exampleDockerfiles lists every example whose Dockerfile must drop root in its
// final stage. Each is a demo app that serves on an unprivileged port and
// writes no files, so running as root buys nothing and trips Semgrep's
// dockerfile missing-user rule (issue #1646).
//
// The repo-root Dockerfile and Dockerfile.goreleaser are absent here because
// they are not examples; they are covered by
// TestSidecarDockerfiles_FinalStageDropsRoot below, which additionally pins the
// uid (issue #1647, ADR-117).
var exampleDockerfiles = []string{
	"demo-app",
	"nextjs",
	"node-express",
	"python-flask",
	"spring-boot",
}

// fromRe matches a Dockerfile `FROM` line, so the last one can be located: only
// the final stage's USER affects the shipped image.
var fromRe = regexp.MustCompile(`(?mi)^\s*FROM\s`)

// userRe captures the account of a Dockerfile `USER` instruction, with the
// optional `:group` suffix excluded from the capture.
var userRe = regexp.MustCompile(`(?mi)^\s*USER\s+([^\s:]+)`)

// TestExampleDockerfiles_FinalStageDropsRoot verifies that every example
// Dockerfile switches to a non-root account in its final stage.
//
// A missing USER is invisible in every other check: the image builds green, the
// container starts, and the app serves correctly — it just serves as uid 0. The
// five examples all shipped that way until issue #1646, each one an open Semgrep
// missing-user finding. This test is what stops a sixth example, or a rewritten
// final stage, from reintroducing it.
func TestExampleDockerfiles_FinalStageDropsRoot(t *testing.T) {
	for _, example := range exampleDockerfiles {
		t.Run(example, func(t *testing.T) {
			path := filepath.Join(examplesRoot, example, "Dockerfile")

			data, err := os.ReadFile(path) // #nosec G304 -- path is built from a constant list of repo-local examples
			if err != nil {
				t.Fatalf("reading %s: %v", path, err)
			}
			content := string(data)

			stages := fromRe.FindAllStringIndex(content, -1)
			if len(stages) == 0 {
				t.Fatalf("%s: no FROM instruction found — has the Dockerfile syntax moved?", path)
			}
			finalStage := content[stages[len(stages)-1][0]:]

			match := userRe.FindStringSubmatch(finalStage)
			if match == nil {
				t.Fatalf("%s: final stage has no USER instruction, so the container runs as root. "+
					"Add a non-root account (the official node images already ship `node`) and "+
					"switch to it after the COPY instructions.", path)
			}

			switch user := match[1]; strings.ToLower(user) {
			case "root", "0":
				t.Errorf("%s: final stage sets USER %q, which is still root — use an unprivileged account", path, user)
			}
		})
	}
}

// sidecarDockerfiles are the two repo-root Dockerfiles that produce the
// published sidecar image: the multi-stage one used by the dev compose stack,
// and the runtime-only one goreleaser builds releases from. They must stay in
// step — a release built from one and verified against the other is how a
// regression ships unnoticed.
var sidecarDockerfiles = []string{
	"../../../Dockerfile",
	"../../../Dockerfile.goreleaser",
}

// sidecarRuntimeUID is the uid the sidecar runs as, locked by ADR-117. It is
// asserted against every file that names it, so a future edit cannot drift the
// compose init service's chown away from the image's USER: the chown would then
// hand the volume to an account the sidecar does not run as, which looks like a
// successful upgrade and fails at the first certificate read.
const sidecarRuntimeUID = "10001"

// composeTemplatesNamingTheUID are the generated-stack templates whose
// vibewarden-init service chowns the cert volume to sidecarRuntimeUID.
var composeTemplatesNamingTheUID = []string{
	"docker-compose.yml.tmpl",
	"sidecar-compose.yml.tmpl",
}

// TestSidecarDockerfiles_FinalStageDropsRoot verifies that the published
// VibeWarden image runs as a fixed non-root uid.
//
// Until issue #1647 neither repo-root Dockerfile had a USER instruction, so the
// sidecar ran as uid 0 while docs/production-hardening.md already claimed the
// opposite. Nothing else catches this: the image builds, the container starts,
// and the proxy serves correctly — it just serves as root.
//
// The USER must be numeric, not the account name, so that
// `docker inspect --format '{{.Config.User}}'` reports 10001:10001 and
// Kubernetes runAsNonRoot can verify it (it cannot resolve names).
func TestSidecarDockerfiles_FinalStageDropsRoot(t *testing.T) {
	for _, path := range sidecarDockerfiles {
		t.Run(filepath.Base(path), func(t *testing.T) {
			data, err := os.ReadFile(path) // #nosec G304 -- path is from a constant list of repo-local Dockerfiles
			if err != nil {
				t.Fatalf("reading %s: %v", path, err)
			}
			content := string(data)

			stages := fromRe.FindAllStringIndex(content, -1)
			if len(stages) == 0 {
				t.Fatalf("%s: no FROM instruction found — has the Dockerfile syntax moved?", path)
			}
			finalStage := content[stages[len(stages)-1][0]:]

			match := userRe.FindStringSubmatch(finalStage)
			if match == nil {
				t.Fatalf("%s: final stage has no USER instruction, so the sidecar runs as root. "+
					"Add `USER %s:%s` after the COPY instructions (ADR-117).", path, sidecarRuntimeUID, sidecarRuntimeUID)
			}

			switch user := match[1]; {
			case strings.EqualFold(user, "root"), user == "0":
				t.Errorf("%s: final stage sets USER %q, which is still root — use uid %s", path, user, sidecarRuntimeUID)
			case user != sidecarRuntimeUID:
				t.Errorf("%s: final stage sets USER %q, want the numeric uid %s. "+
					"A name makes `docker inspect .Config.User` unverifiable and breaks k8s runAsNonRoot; "+
					"a different uid drifts from the compose init service's chown.", path, user, sidecarRuntimeUID)
			}

			// HOME must be explicit: a compose `user: "10001:10001"` override
			// bypasses the /etc/passwd lookup, leaving HOME=/, and
			// caddy.AppDataDir() then falls back to ./caddy — certificates
			// written into the container's rootfs instead of the volume.
			if !strings.Contains(finalStage, "ENV HOME=/root") {
				t.Errorf("%s: final stage does not set ENV HOME=/root; without it a compose `user:` "+
					"override makes Caddy write certificates into the rootfs (ADR-117 §2).", path)
			}
		})
	}
}

// TestComposeTemplates_InitServiceUIDMatchesImage pins the uid the generated
// stacks' vibewarden-init service chowns the cert volume to against the uid the
// image actually runs as. These live in four different files; this is the only
// check that reads them together.
func TestComposeTemplates_InitServiceUIDMatchesImage(t *testing.T) {
	want := "/bin/chown\", \"-R\", \"" + sidecarRuntimeUID + ":" + sidecarRuntimeUID + "\", \"/data"

	for _, name := range composeTemplatesNamingTheUID {
		t.Run(name, func(t *testing.T) {
			data, err := templates.FS.ReadFile(name)
			if err != nil {
				t.Fatalf("reading embedded template %s: %v", name, err)
			}
			content := string(data)

			if !strings.Contains(content, "vibewarden-init:") {
				t.Fatalf("%s: no vibewarden-init service — an upgraded stack would leave the cert "+
					"volume root-owned and the sidecar unable to read it (ADR-117 §5)", name)
			}
			if !strings.Contains(content, want) {
				t.Errorf("%s: vibewarden-init does not chown to uid %s; it must match the Dockerfiles' USER",
					name, sidecarRuntimeUID)
			}
			// Without an explicit empty command the image's CMD ["serve"] is
			// appended to the chown argument list and the container exits
			// non-zero, holding the sidecar down behind a failed dependency.
			if !strings.Contains(content, "command: []") {
				t.Errorf("%s: vibewarden-init has no `command: []`, so the image's CMD is appended to chown", name)
			}
		})
	}
}
