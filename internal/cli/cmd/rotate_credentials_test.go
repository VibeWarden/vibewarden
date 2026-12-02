package cmd_test

import (
	"strings"
	"testing"

	"github.com/vibewarden/vibewarden/internal/cli/cmd"
)

// TestRotateCredentialsFlagRegistered verifies that --rotate-credentials is
// available on both commands that generate credentials (#1538 / ADR-115) and
// that each flag's one-line usage names the follow-up that makes rotation
// usable on that command.
//
// The two differ on purpose: `vibew generate` only rewrites files, so the next
// start needs 'vibew down -v'; `vibew dev` is starting the stack right now, so
// the volume has to go in the same run via --rebuild --volumes.
func TestRotateCredentialsFlagRegistered(t *testing.T) {
	tests := []struct {
		command   string
		wantUsage string
	}{
		{command: "dev", wantUsage: "--rebuild --volumes"},
		{command: "generate", wantUsage: "down -v"},
	}

	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			root := cmd.NewRootCmd("test")
			sub, _, err := root.Find([]string{tt.command})
			if err != nil {
				t.Fatalf("Find(%s) error: %v", tt.command, err)
			}
			flag := sub.Flags().Lookup("rotate-credentials")
			if flag == nil {
				t.Fatalf("expected --rotate-credentials to be registered on %q", tt.command)
			}
			if flag.DefValue != "false" {
				t.Errorf("--rotate-credentials default = %q on %q, want \"false\": reuse must be the default",
					flag.DefValue, tt.command)
			}
			if !strings.Contains(flag.Usage, tt.wantUsage) {
				t.Errorf("--rotate-credentials usage on %q must name %q, got %q",
					tt.command, tt.wantUsage, flag.Usage)
			}
		})
	}
}

// TestRotateCredentialsHelpTextExplainsReuse asserts that the help text of
// both commands documents the reuse default, so users are not left believing
// credentials still rotate on every run, and that each one spells out the
// rotation sequence that actually works for it.
func TestRotateCredentialsHelpTextExplainsReuse(t *testing.T) {
	tests := []struct {
		command string
		want    []string
	}{
		{
			command: "dev",
			// The one-command path: dev refuses a bare --rotate-credentials on a
			// project with a vibew-managed kratos-db, so the help must show the
			// combination that succeeds.
			want: []string{"--rotate-credentials", "reused", "vibew dev --rebuild --volumes --rotate-credentials"},
		},
		{
			command: "generate",
			want:    []string{"--rotate-credentials", "reused", "vibew down -v --yes"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			root := cmd.NewRootCmd("test")
			sub, _, err := root.Find([]string{tt.command})
			if err != nil {
				t.Fatalf("Find(%s) error: %v", tt.command, err)
			}

			var out strings.Builder
			sub.SetOut(&out)
			sub.SetErr(&out)
			sub.HelpFunc()(sub, []string{})
			help := out.String()

			for _, want := range tt.want {
				if !strings.Contains(help, want) {
					t.Errorf("%s help text missing %q\nhelp:\n%s", tt.command, want, help)
				}
			}
		})
	}
}

// TestDownHelpNamesCredentialFiles pins the `vibew down` help text to the
// behaviour ADR-115 gave -v: the credential files are deleted with the
// volumes. The wording has to match llms-full.txt's `vibew down` row, which is
// what agents read instead of --help.
func TestDownHelpNamesCredentialFiles(t *testing.T) {
	root := cmd.NewRootCmd("test")
	sub, _, err := root.Find([]string{"down"})
	if err != nil {
		t.Fatalf("Find(down) error: %v", err)
	}

	var out strings.Builder
	sub.SetOut(&out)
	sub.SetErr(&out)
	sub.HelpFunc()(sub, []string{})
	help := out.String()

	for _, want := range []string{
		".vibewarden/generated/.credentials",
		".vibewarden/generated/.env",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("down help text missing %q\nhelp:\n%s", want, help)
		}
	}

	flag := sub.Flags().Lookup("volumes")
	if flag == nil {
		t.Fatal("expected --volumes to be registered on down")
	}
	if !strings.Contains(flag.Usage, ".credentials") {
		t.Errorf("--volumes usage must name the deleted credential files, got %q", flag.Usage)
	}
}
