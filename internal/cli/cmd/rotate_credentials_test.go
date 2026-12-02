package cmd_test

import (
	"strings"
	"testing"

	"github.com/vibewarden/vibewarden/internal/cli/cmd"
)

// TestRotateCredentialsFlagRegistered verifies that --rotate-credentials is
// available on both commands that generate credentials (#1538 / ADR-115).
func TestRotateCredentialsFlagRegistered(t *testing.T) {
	for _, name := range []string{"dev", "generate"} {
		t.Run(name, func(t *testing.T) {
			root := cmd.NewRootCmd("test")
			sub, _, err := root.Find([]string{name})
			if err != nil {
				t.Fatalf("Find(%s) error: %v", name, err)
			}
			flag := sub.Flags().Lookup("rotate-credentials")
			if flag == nil {
				t.Fatalf("expected --rotate-credentials to be registered on %q", name)
			}
			if flag.DefValue != "false" {
				t.Errorf("--rotate-credentials default = %q on %q, want \"false\": reuse must be the default",
					flag.DefValue, name)
			}
			if !strings.Contains(flag.Usage, "down -v") {
				t.Errorf("--rotate-credentials usage on %q must name the required follow-up command, got %q",
					name, flag.Usage)
			}
		})
	}
}

// TestRotateCredentialsHelpTextExplainsReuse asserts that the help text of
// both commands documents the reuse default, so users are not left believing
// credentials still rotate on every run.
func TestRotateCredentialsHelpTextExplainsReuse(t *testing.T) {
	for _, name := range []string{"dev", "generate"} {
		t.Run(name, func(t *testing.T) {
			root := cmd.NewRootCmd("test")
			sub, _, err := root.Find([]string{name})
			if err != nil {
				t.Fatalf("Find(%s) error: %v", name, err)
			}

			var out strings.Builder
			sub.SetOut(&out)
			sub.SetErr(&out)
			sub.HelpFunc()(sub, []string{})
			help := out.String()

			for _, want := range []string{"--rotate-credentials", "reused", "vibew down -v --yes"} {
				if !strings.Contains(help, want) {
					t.Errorf("%s help text missing %q\nhelp:\n%s", name, want, help)
				}
			}
		})
	}
}
