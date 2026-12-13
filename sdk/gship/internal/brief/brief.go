// Package brief generates the standard sub-agent brief for a stage and the
// model table in effect, so briefs are generated, not retyped.
package brief

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

// StageJob maps a /shipit stage to the model-table job that runs it.
var StageJob = map[string]string{
	"design": "explore", "build": "write-unit", "test": "write-unit", "validate": "verify",
	"review": "native-review", "second-review": "second-review", "triage": "triage",
	"merge": "status", "ship": "verify", "verify": "verify", "status": "status", "hard": "hard-code",
}

var stageRead = map[string][]string{
	"design":   {"the area's AGENTS.md", "one finished neighbour like the goal"},
	"build":    {"the plan in the PR body", "the area's AGENTS.md", "the README with the format spec, if the unit has one"},
	"test":     {"the area's AGENTS.md (its test targets)"},
	"validate": {"validate.run in the config", "the demo rule (demo.skill / demo.path)"},
	"review":   {"the PR diff (gh pr diff <PR>)"},
	"triage":   {"the review records: gship review status <PR> --json"},
	"merge":    {"gship gates <PR> --only reviews,ci,evidence,extra,rules"},
	"ship":     {"ship.rules in the config", "gship lkg show --pr <PR>"},
	"verify":   {"verify in the config", "gship soak status <PR>"},
}

var stageReport = map[string]string{
	"design":   "the plan as the PR body's first lines: goal, units of work (disjoint files), how each is checked",
	"build":    "files changed, the test command and its last lines of output, anything left undone",
	"test":     "the test command, pass/fail counts, the failing names with one log line each",
	"validate": "the command run, the evidence file paths, one sentence on what the output shows",
	"review":   "the gship review record path and its body line; nothing else",
	"triage":   "per concern: fixed (file:line) or rejected (why); then the gship review triage command you ran",
	"merge":    "the gship merge output; never run the merge without the user's word",
	"ship":     "the ship rule that matched, the command run, the gate 4 line from gship gates --only shipped",
	"verify":   "each verify reading with its time; gship soak status output",
}

// Text renders the brief.
func Text(c *shipit.Config, rep shipit.Report, root, stage, runID string) (string, error) {
	job, ok := StageJob[stage]
	if !ok {
		keys := make([]string, 0, len(StageJob))
		for k := range StageJob {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return "", fmt.Errorf("unknown stage %q (one of %s)", stage, strings.Join(keys, ", "))
	}
	m := c.Models[job]
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	w("BRIEF %s (job %s: model %s, effort %s, at most %d agents)", stage, job, m.Model, firstOf(m.Effort, "default"), max(m.MaxAgents, 1))
	w("")
	w("Worktree: %s", root)
	w("  Work only here. Never edit, branch or commit in the main checkout.")
	w("")
	w("Read first:")
	for _, n := range []string{"AGENTS.md", "CLAUDE.md"} {
		if _, err := os.Stat(filepath.Join(root, n)); err == nil {
			w("  - %s", filepath.Join(root, n))
			break
		}
	}
	if rep.Path != "" {
		w("  - %s", rep.Path)
	}
	for _, r := range stageRead[stage] {
		w("  - %s", r)
	}
	w("")
	w("Test command (run it; it must pass before you report):")
	if len(c.Checks) == 0 {
		w("  - (none configured: use the test target the area's AGENTS.md names)")
	}
	for _, k := range c.Checks {
		w("  - %s: %s", k.Name, k.Run)
	}
	w("")
	w("Rules:")
	w("  - Accuracy: every claim traces to output you ran. Paste real output; never invent it. No \"should\", no \"likely\".")
	w("  - Privacy: no credential-shaped lines, login names or home paths in files or commands; write ~, $HOME or <u>;")
	w("    pipe pasted output through sed \"s#$USER#<u>#g\". Never skip or switch off a hook.")
	w("  - Scope: your unit's files only. Do not merge, deploy, push outside gss, or change the config.")
	for _, h := range c.Hazards {
		w("  - Hazard: %s", h)
	}
	w("")
	w("Ledger (one line each, at the start and the end of your unit):")
	id := firstOf(runID, "<run-id>")
	w("  gship run update %s --stage %s --state running --owner <your name> --note \"<unit>\"", id, stage)
	w("  gship run update %s --stage %s --state done --note \"<one line>\" --model %s --tokens-in N --tokens-out M --usd X", id, stage, m.Model)
	w("  (use --state failed or --state blocked --blocker \"<what a human must do>\" when it is not done)")
	w("")
	w("Report: %s.", stageReport[stage])
	return b.String(), nil
}

// ModelRow is one line of the model table.
type ModelRow struct {
	Job       string `json:"job"`
	Model     string `json:"model"`
	Effort    string `json:"effort,omitempty"`
	MaxAgents int    `json:"max_agents"`
	Default   string `json:"default"`
	Source    string `json:"source"` // default | config
}

// Models lists the table in effect next to the defaults.
func Models(c *shipit.Config) []ModelRow {
	def := shipit.Defaults().Models
	var out []ModelRow
	for _, j := range shipit.Jobs {
		m, d := c.Models[j], def[j]
		src := "default"
		if m != d {
			src = "config"
		}
		out = append(out, ModelRow{Job: j, Model: m.Model, Effort: m.Effort, MaxAgents: m.MaxAgents, Default: d.Model + "/" + d.Effort, Source: src})
	}
	for j, m := range c.Models {
		if !slices.Contains(shipit.Jobs, j) {
			out = append(out, ModelRow{Job: j, Model: m.Model, Effort: m.Effort, MaxAgents: m.MaxAgents, Source: "config"})
		}
	}
	return out
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
