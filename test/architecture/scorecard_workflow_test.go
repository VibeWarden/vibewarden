// Package architecture_test — OpenSSF Scorecard workflow invariants (issue #495).
//
// .github/workflows/scorecard.yml publishes its results to api.scorecard.dev,
// and that API rejects results produced by a workflow that breaks any of its
// structural restrictions:
//
//	https://github.com/ossf/scorecard-action#workflow-restrictions
//
// None of those restrictions are visible in the workflow itself — a violation
// surfaces only as a rejected publish on a scheduled run that nobody is
// watching. The assertions below pin them so an edit that would strand the
// results fails locally instead.
package architecture_test

import (
	"go/build"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// scorecardWorkflow is the subset of GitHub Actions workflow syntax the
// Scorecard publishing restrictions apply to.
type scorecardWorkflow struct {
	Env      map[string]string       `yaml:"env"`
	Defaults map[string]any          `yaml:"defaults"`
	Perms    map[string]string       `yaml:"permissions"`
	Jobs     map[string]scorecardJob `yaml:"jobs"`
}

type scorecardJob struct {
	RunsOn    string            `yaml:"runs-on"`
	Env       map[string]string `yaml:"env"`
	Defaults  map[string]any    `yaml:"defaults"`
	Perms     map[string]string `yaml:"permissions"`
	Services  map[string]any    `yaml:"services"`
	Container map[string]any    `yaml:"container"`
	Steps     []scorecardStep   `yaml:"steps"`
}

type scorecardStep struct {
	Name string         `yaml:"name"`
	Uses string         `yaml:"uses"`
	Run  string         `yaml:"run"`
	With map[string]any `yaml:"with"`
}

// approvedScorecardActions is the allow-list the Scorecard API enforces on the
// job containing ossf/scorecard-action.
var approvedScorecardActions = []string{
	"actions/checkout",
	"actions/upload-artifact",
	"github/codeql-action/upload-sarif",
	"ossf/scorecard-action",
	"step-security/harden-runner",
}

func TestScorecardWorkflow_SatisfiesPublishingRestrictions(t *testing.T) {
	sentinel, err := build.Default.Import("github.com/vibewarden/vibewarden/internal/ports", "", build.FindOnly)
	if err != nil {
		t.Fatalf("locating module root via internal/ports: %v", err)
	}
	repoRoot := filepath.Dir(filepath.Dir(sentinel.Dir))

	path := filepath.Join(repoRoot, ".github", "workflows", "scorecard.yml")
	raw, err := os.ReadFile(path) //nolint:gosec // fixed path inside the repo
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}

	var wf scorecardWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}

	t.Run("no workflow-level env or defaults", func(t *testing.T) {
		if len(wf.Env) != 0 {
			t.Errorf("workflow declares top-level env %v; the Scorecard API rejects results from a workflow with top-level env vars", wf.Env)
		}
		if len(wf.Defaults) != 0 {
			t.Errorf("workflow declares top-level defaults %v; the Scorecard API rejects results from a workflow with top-level defaults", wf.Defaults)
		}
	})

	t.Run("no workflow-level write permission", func(t *testing.T) {
		for scope, level := range wf.Perms {
			if level == "write" {
				t.Errorf("workflow-level permission %q is %q; the Scorecard API rejects results from a workflow with write permissions outside the job", scope, level)
			}
		}
	})

	job, ok := wf.Jobs["analysis"]
	if !ok {
		t.Fatalf("workflow has no %q job; jobs present: %v", "analysis", wf.Jobs)
	}

	t.Run("only the scorecard job requests id-token: write", func(t *testing.T) {
		for name, j := range wf.Jobs {
			if name == "analysis" {
				continue
			}
			if j.Perms["id-token"] == "write" {
				t.Errorf("job %q requests id-token: write; only the job running ossf/scorecard-action may", name)
			}
		}
		if job.Perms["id-token"] != "write" {
			t.Errorf("analysis job permissions have id-token=%q, want \"write\" (needed to sign published results)", job.Perms["id-token"])
		}
		if job.Perms["security-events"] != "write" {
			t.Errorf("analysis job permissions have security-events=%q, want \"write\" (needed for the SARIF upload to the Security tab)", job.Perms["security-events"])
		}
	})

	t.Run("job shape", func(t *testing.T) {
		if len(job.Env) != 0 {
			t.Errorf("analysis job declares env %v; the Scorecard job may not set env vars", job.Env)
		}
		if len(job.Defaults) != 0 {
			t.Errorf("analysis job declares defaults %v; the Scorecard job may not set defaults", job.Defaults)
		}
		if len(job.Services) != 0 || len(job.Container) != 0 {
			t.Errorf("analysis job declares a container or services; the Scorecard job may use neither")
		}
		if !strings.HasPrefix(job.RunsOn, "ubuntu-") {
			t.Errorf("analysis job runs-on %q, want an ubuntu-* hosted runner", job.RunsOn)
		}
	})

	t.Run("steps use only approved actions", func(t *testing.T) {
		for _, step := range job.Steps {
			if step.Run != "" {
				t.Errorf("step %q has a run command; the Scorecard job may only use actions from the approved list", step.Name)
				continue
			}
			action, _, _ := strings.Cut(step.Uses, "@")
			if !slices.Contains(approvedScorecardActions, action) {
				t.Errorf("step %q uses %q, which is not on the Scorecard API's approved list %v", step.Name, action, approvedScorecardActions)
			}
		}
	})

	t.Run("results are published as SARIF", func(t *testing.T) {
		var found bool
		for _, step := range job.Steps {
			action, _, _ := strings.Cut(step.Uses, "@")
			if action != "ossf/scorecard-action" {
				continue
			}
			found = true
			if got := step.With["results_format"]; got != "sarif" {
				t.Errorf("results_format = %v, want \"sarif\" (GitHub's scanning dashboard reads SARIF)", got)
			}
			if got := step.With["publish_results"]; got != true {
				t.Errorf("publish_results = %v, want true", got)
			}
		}
		if !found {
			t.Error("workflow never runs ossf/scorecard-action")
		}
	})
}
