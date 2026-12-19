package templates_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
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
// The repo-root Dockerfile and Dockerfile.goreleaser are deliberately absent:
// they are tracked separately and are not examples.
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
