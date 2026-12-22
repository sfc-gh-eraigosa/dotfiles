package updplan

import (
	"strings"
	"testing"
)

const workstationPlan = `version: 1
update:
  baseline: app
  inputs:
    - {id: node, prompt: "which node?", default: x}
  repos:
    app: {path: ~/app, stamp: ~/.stamp}
  steps:
    - {id: app.preflight, kind: run, repo: app, runs_on: workstation, run: ./preflight.sh}
    - {id: app.sync, kind: sync, repo: app, needs: [app.preflight]}
    - {id: app.converge, kind: run, repo: app, run: ./install.sh, needs: [app.sync]}
    - {id: app.after, kind: run, repo: app, runs_on: workstation, run: ./after.sh, needs: [app.converge]}
`

func TestWorkstationStepIsNotAHostStep(t *testing.T) {
	p, err := Parse([]byte(workstationPlan))
	if err != nil {
		t.Fatal(err)
	}
	pre, _ := p.Step("app.preflight")
	conv, _ := p.Step("app.converge")
	if !pre.OnWorkstation() || conv.OnWorkstation() {
		t.Fatalf("preflight %+v converge %+v", pre, conv)
	}
	// the host's inputs never reach the workstation's shell
	if len(p.InputsFor(pre)) != 0 || len(p.InputsFor(conv)) != 1 {
		t.Fatal("an unqualified input goes to host run steps only")
	}
	// the headline and the branch restore are about the host's clone
	if e, ok := p.Entry(); !ok || e.Run != "./install.sh" || e.Others != 0 {
		t.Fatalf("entry %+v", e)
	}
	if last, _ := p.LastStepUsing("app", false); last != "app.converge" {
		t.Fatalf("last step on the host's clone = %s", last)
	}
}

func TestWorkstationStepRejects(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, want string }{
		"unknown value": {"runs_on: workstation, run: ./preflight.sh", "runs_on: laptop, run: ./preflight.sh", `runs_on: must be host or workstation, got "laptop"`},
		"sync step":     {"kind: sync, repo: app", "kind: sync, repo: app, runs_on: workstation", "runs_on: only run steps"},
		"interactive":   {"run: ./preflight.sh", "run: ./preflight.sh, interactive: true", "runs_on: a workstation step cannot be interactive"},
		"bound input":   {"default: x}", "default: x, needed_by: [app.preflight]}", "runs on the workstation"},
	} {
		_, err := Parse([]byte(strings.Replace(workstationPlan, tc.old, tc.new, 1)))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Updating the workstation itself, a workstation step uses the clone the sync
// just switched: the branch must not be put back before it has run.
func TestRestoreWaitsForAWorkstationStepOnTheSameMachine(t *testing.T) {
	p, err := Parse([]byte(`version: 1
update:
  repos:
    r: { path: r, branches: [main] }
  steps:
    - { id: r.sync, kind: sync, repo: r }
    - { id: r.check, kind: run, run: ./check.sh, repo: r, runs_on: workstation, needs: [r.sync] }
`))
	if err != nil {
		t.Fatal(err)
	}
	for same, want := range map[bool]string{true: "r.check", false: "r.sync"} {
		if got, _ := p.LastStepUsing("r", same); got != want {
			t.Errorf("same machine %v: %s, want %s", same, got, want)
		}
	}
}
