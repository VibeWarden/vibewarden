package cmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vibewarden/vibewarden/internal/cli/cmd"
)

// runInitIn runs `vibew init` with args inside dir and returns the resulting
// vibewarden.yaml contents.
func runInitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()

	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	root := cmd.NewRootCmd("test")
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"init"}, args...))
	if err := root.Execute(); err != nil {
		t.Fatalf("init failed: %v\n%s", err, out.String())
	}

	data, err := os.ReadFile(filepath.Join(dir, "vibewarden.yaml"))
	if err != nil {
		t.Fatalf("reading vibewarden.yaml: %v", err)
	}
	return string(data)
}

// insertedLines matches got against orig line by line, in order, and returns
// the lines present only in got. It fails the test when a line of orig is
// missing from got — that is a destructive rewrite of the user's file.
func insertedLines(t *testing.T, orig, got string) []string {
	t.Helper()

	origLines := strings.Split(orig, "\n")
	gotLines := strings.Split(got, "\n")

	var extra []string
	j := 0
	for _, want := range origLines {
		for j < len(gotLines) && gotLines[j] != want {
			extra = append(extra, gotLines[j])
			j++
		}
		if j == len(gotLines) {
			t.Fatalf("line %q from the original file is missing after the edit\n\n--- original ---\n%s\n--- got ---\n%s", want, orig, got)
		}
		j++
	}
	extra = append(extra, gotLines[j:]...)
	return extra
}

// TestInitThenAddAuth_PreservesEverythingButTheAddedBlock is the acceptance
// criterion from issue #1537, item 1: round-trip the `vibew init` output
// through `vibew add auth` and diff everything except the added block.
//
// `vibew add auth` must be a node-based upsert: 2-space indentation, blank
// lines, inline comments and the trailing commented-out "Escape hatches"
// stanza all have to survive untouched. Only the kratos/auth block may be new.
func TestInitThenAddAuth_PreservesEverythingButTheAddedBlock(t *testing.T) {
	parent := scaffoldTestDir(t, false)
	dir := filepath.Join(parent, "roundtripapp")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	original := runInitIn(t, dir)

	// Sanity-check the fixture: the init output must actually contain the
	// formatting we claim to protect, otherwise this test proves nothing.
	for _, want := range []string{
		"\n\nserver:\n",          // blank line between sections
		"  port: 8443",           // 2-space indentation
		"# Escape hatches",       // trailing commented-out stanza
		"#   compose_file: \"\"", // last line of that stanza
	} {
		if !strings.Contains(original, want) {
			t.Fatalf("init output lacks %q — fixture assumption broken:\n%s", want, original)
		}
	}

	if _, err := runAddCmd(t, dir, "auth"); err != nil {
		t.Fatalf("add auth: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "vibewarden.yaml"))
	if err != nil {
		t.Fatalf("reading back: %v", err)
	}
	got := string(data)

	extra := insertedLines(t, original, got)

	// Every inserted line must belong to the kratos/auth block: a comment, a
	// blank separator, or an indented/top-level key of those two sections.
	allowed := map[string]bool{
		"":                                 true,
		"kratos:":                          true,
		"auth:":                            true,
		"  public_url: http://kratos:4433": true,
		"  admin_url: http://kratos:4434":  true,
		"  mode: kratos":                   true,
		"  session_cookie_name: ory_kratos_session": true,
		"  public_paths:": true,
		"    - /health":   true,
		"    - /ready":    true,
	}
	for _, line := range extra {
		if allowed[line] || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		t.Errorf("unexpected inserted line %q — add auth must only append the kratos/auth block\n\n--- got ---\n%s", line, got)
	}

	// The added block itself must be present and correctly indented.
	for _, want := range []string{"kratos:", "auth:", "  mode: kratos"} {
		if !strings.Contains(got, want) {
			t.Errorf("result missing %q\n\n--- got ---\n%s", want, got)
		}
	}
}

// TestInitThenAddAuth_IsIdempotentOnFormatting asserts that a second
// formatting-preserving edit (`vibew add metrics` after `vibew add auth`)
// still leaves the untouched parts of the file byte-identical. This guards
// against formatting drift accumulating over successive `vibew add` runs.
func TestInitThenAddAuth_IsIdempotentOnFormatting(t *testing.T) {
	parent := scaffoldTestDir(t, false)
	dir := filepath.Join(parent, "driftapp")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	runInitIn(t, dir)

	if _, err := runAddCmd(t, dir, "auth"); err != nil {
		t.Fatalf("add auth: %v", err)
	}
	afterAuth, err := os.ReadFile(filepath.Join(dir, "vibewarden.yaml"))
	if err != nil {
		t.Fatalf("reading after auth: %v", err)
	}

	if _, err := runAddCmd(t, dir, "metrics"); err != nil {
		t.Fatalf("add metrics: %v", err)
	}
	afterMetrics, err := os.ReadFile(filepath.Join(dir, "vibewarden.yaml"))
	if err != nil {
		t.Fatalf("reading after metrics: %v", err)
	}

	for _, line := range insertedLines(t, string(afterAuth), string(afterMetrics)) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(trimmed, "metrics:") && !strings.HasPrefix(trimmed, "enabled:") && !strings.HasPrefix(trimmed, "path:") {
			t.Errorf("add metrics inserted unrelated line %q\n\n--- got ---\n%s", line, afterMetrics)
		}
	}
}

// TestAddOnFourSpaceConfig_KeepsTheUsersIndentation is the other half of
// issue #1537, item 1. The first fix pinned the encoder to 2 spaces because
// that is what `vibew init` emits — which meant `vibew add` reindented every
// hand-written config that uses a different width, trading one whole-file
// rewrite for another. The write-back must adopt the indentation of the file
// it was given.
func TestAddOnFourSpaceConfig_KeepsTheUsersIndentation(t *testing.T) {
	const fourSpace = `name: "fourspaceapp"

server:
    host: "0.0.0.0"
    port: 8443

upstream:
    host: "127.0.0.1"
    port: 3000

tls:
    enabled: false
`

	dir := scaffoldTestDir(t, false)
	path := filepath.Join(dir, "vibewarden.yaml")
	if err := os.WriteFile(path, []byte(fourSpace), 0o600); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}

	if _, err := runAddCmd(t, dir, "metrics"); err != nil {
		t.Fatalf("add metrics: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading back: %v", err)
	}
	got := string(data)

	for _, line := range insertedLines(t, fourSpace, got) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(trimmed, "metrics:") &&
			!strings.HasPrefix(trimmed, "enabled:") &&
			!strings.HasPrefix(trimmed, "path:") {
			t.Errorf("add metrics rewrote an unrelated line as %q\n\n--- got ---\n%s", line, got)
		}
	}

	// The appended block must follow the file's own width, not vibew's.
	if !strings.Contains(got, "metrics:\n    enabled: true") {
		t.Errorf("appended block does not use the file's 4-space indentation\n\n--- got ---\n%s", got)
	}
	if strings.Contains(got, "\n  port: 8443") {
		t.Errorf("existing keys were reindented to 2 spaces\n\n--- got ---\n%s", got)
	}
}

// TestInitCmd_NameFlag_EchoesEffectiveName is issue #1537, item 2:
// `vibew init --name smokeapp` used to print `Project "app" created!` (the
// directory name) while writing `name: "smokeapp"` to vibewarden.yaml. The
// message must echo the name that was actually written.
func TestInitCmd_NameFlag_EchoesEffectiveName(t *testing.T) {
	tests := []struct {
		name    string
		dirName string
		args    []string
		want    string
		notWant string
	}{
		{
			name:    "explicit --name is echoed",
			dirName: "app",
			args:    []string{"--name", "smokeapp"},
			want:    `Project "smokeapp" created!`,
			notWant: `Project "app" created!`,
		},
		{
			name:    "without --name the directory name is echoed",
			dirName: "plainapp",
			args:    nil,
			want:    `Project "plainapp" created!`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := scaffoldTestDir(t, false)
			dir := filepath.Join(parent, tt.dirName)
			if err := os.MkdirAll(dir, 0o750); err != nil {
				t.Fatalf("mkdir: %v", err)
			}

			origDir, err := os.Getwd()
			if err != nil {
				t.Fatalf("getwd: %v", err)
			}
			if err := os.Chdir(dir); err != nil {
				t.Fatalf("chdir: %v", err)
			}
			t.Cleanup(func() { _ = os.Chdir(origDir) })

			root := cmd.NewRootCmd("test")
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetErr(&out)
			root.SetArgs(append([]string{"init"}, tt.args...))
			if err := root.Execute(); err != nil {
				t.Fatalf("init: %v\n%s", err, out.String())
			}

			got := out.String()
			if !strings.Contains(got, tt.want) {
				t.Errorf("init output missing %q:\n%s", tt.want, got)
			}
			if tt.notWant != "" && strings.Contains(got, tt.notWant) {
				t.Errorf("init output still contains the directory-derived name %q:\n%s", tt.notWant, got)
			}

			// The echoed name must match the name: written to the config.
			data, err := os.ReadFile(filepath.Join(dir, "vibewarden.yaml"))
			if err != nil {
				t.Fatalf("reading vibewarden.yaml: %v", err)
			}
			wantField := strings.TrimSuffix(strings.TrimPrefix(tt.want, `Project `), ` created!`)
			if !strings.Contains(string(data), "name: "+wantField) {
				t.Errorf("vibewarden.yaml should carry name: %s\n%s", wantField, data)
			}
		})
	}
}
