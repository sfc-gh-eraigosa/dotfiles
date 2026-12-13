package brief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

func TestText(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "CLAUDE.md"), []byte("x"), 0o600)
	cfg, rep, _ := shipit.Load([]byte("checks:\n  - {name: unit, run: make test}\nhazards: [\"kill by PID\"]\nmodels:\n  verify: {model: haiku, effort: low, max_agents: 3}\n"))
	rep.Path = filepath.Join(root, ".shipit.yaml")
	for stage, want := range map[string][]string{
		"validate": {"BRIEF validate (job verify: model haiku, effort low, at most 3 agents)", "unit: make test", "Hazard: kill by PID", "CLAUDE.md", ".shipit.yaml", "Report: the command run"},
		"review":   {"job native-review: model opus", "gh pr diff"},
		"triage":   {"gship review triage"},
	} {
		got, err := Text(cfg, rep, root, stage, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: missing %q\n%s", stage, w, got)
			}
		}
	}
	if _, err := Text(cfg, rep, root, "lunch", ""); err == nil || !strings.Contains(err.Error(), "design") {
		t.Fatal(err)
	}
}

func TestModels(t *testing.T) {
	cfg, _, _ := shipit.Load([]byte("models:\n  verify: {model: haiku, effort: low, max_agents: 3}\n  extra-job: opus/high\n"))
	rows := Models(cfg)
	src := map[string]string{}
	for _, r := range rows {
		src[r.Job] = r.Source
	}
	if src["verify"] != "config" || src["explore"] != "default" || src["extra-job"] != "config" || len(rows) != len(shipit.Jobs)+1 {
		t.Fatalf("%+v", rows)
	}
}
