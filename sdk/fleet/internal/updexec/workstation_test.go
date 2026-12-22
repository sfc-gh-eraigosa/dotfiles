package updexec

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/updplan"
)

func workstationStep(run string) updplan.Step {
	return updplan.Step{ID: "pre", Kind: updplan.KindRun, RunsOn: updplan.RunsOnWorkstation, Run: run, Expect: updplan.Expect{Exit: []int{0}}}
}

// A workstation step runs in a shell on this machine, knows which host the
// update is for, and gets neither the sudo preamble nor the answers on stdin:
// those belong to the host.
func TestWorkstationStepRunsHereWithTheHostsName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("FLEET_NO_LOCAL", "1") // about hosts; this step has no ssh form
	var lines, errs []string
	c := Console{
		R:        runner.Exec{},
		Line:     func(_, l string) { lines = append(lines, l) },
		ErrLine:  func(_, l string) { errs = append(errs, l) },
		Stdin:    func(updplan.Step) string { return "sudo-password\n" },
		Preamble: func(updplan.Step) string { return "touch ~/preamble; " },
	}
	st := workstationStep(`echo "for $FLEET_HOST in $PWD"; echo "WARNING: x" >&2; cat > stdin`)
	for name, io := range map[string]StepIO{"cli": c, "tui": Background{c}} {
		lines, errs = nil, nil
		rep := Executor{IO: io}.RunHost("no-such-host'; x", updplan.Plan{Steps: []updplan.Step{st}})
		if rep.Failed() {
			t.Fatalf("%s: %+v", name, rep.Results)
		}
		if got := strings.Join(lines, "\n"); got != "for no-such-host'; x in "+home {
			t.Errorf("%s: ran %q", name, got)
		}
		if len(errs) != 1 || errs[0] != "WARNING: x" {
			t.Errorf("%s: warnings %q", name, errs)
		}
		if w := rep.Results[0].Warnings; len(w) != 1 || w[0] != "x" {
			t.Errorf("%s: the report lacks the warning: %q", name, w)
		}
		if b, _ := os.ReadFile(filepath.Join(home, "stdin")); len(b) != 0 {
			t.Errorf("%s: stdin reached the workstation: %q", name, b)
		}
		if _, err := os.Stat(filepath.Join(home, "preamble")); err == nil {
			t.Errorf("%s: the host's preamble ran here", name)
		}
	}
}

// A runner with no local lane must refuse, never send the script to the host.
func TestWorkstationStepNeverGoesToTheHost(t *testing.T) {
	r := runner.Fake{Out: map[string]string{"pi": "ran on the host"}}
	rep := Executor{IO: Console{R: r}}.RunHost("pi", updplan.Plan{Steps: []updplan.Step{workstationStep("true")}})
	if !rep.Failed() || !strings.Contains(rep.Results[0].Reason, "workstation") {
		t.Fatalf("%+v", rep.Results)
	}
}

func TestDryRunSaysAWorkstationStepRunsHere(t *testing.T) {
	ls, err := Executor{}.Scripts(updplan.Plan{}, workstationStep("true"))
	if err != nil || len(ls) != 1 || !strings.Contains(ls[0].Label, "on this machine") {
		t.Fatalf("%+v %v", ls, err)
	}
}

// The TUI updates hosts at once; their workstation steps share one machine and
// often one checkout, so they take turns.
func TestWorkstationStepsOfDifferentHostsTakeTurns(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/sh")
	var wg sync.WaitGroup
	for _, h := range []string{"a", "b", "c"} {
		wg.Go(func() {
			st := workstationStep("mkdir ~/busy && sleep 0.1 && rmdir ~/busy")
			if rep := (Executor{IO: Console{R: runner.Exec{}}}).RunHost(h, updplan.Plan{Steps: []updplan.Step{st}}); rep.Failed() {
				t.Errorf("%s overlapped: %+v", h, rep.Results)
			}
		})
	}
	wg.Wait()
}

func TestWorkstationWarningSurvivesARetry(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	st := workstationStep(`[ -e ~/tried ] || { touch ~/tried; echo "WARNING: first" >&2; exit 1; }`)
	st.Retry = updplan.Retry{Attempts: 2, On: []updplan.RetryOn{updplan.RetryOnAny}}
	rep := Executor{IO: Console{R: runner.Exec{}}}.RunHost("pi", updplan.Plan{Steps: []updplan.Step{st}})
	if r := rep.Results[0]; r.Status != OK || len(r.Warnings) != 1 || r.Warnings[0] != "first" {
		t.Fatalf("%+v", r)
	}
}

// Waiting for a turn is not running: it must not use up the step's timeout, and
// the log says why nothing happens.
func TestWaitingForATurnDoesNotTimeTheStepOut(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	workstationTurn <- struct{}{}
	time.AfterFunc(300*time.Millisecond, func() { <-workstationTurn })
	st := workstationStep("true")
	st.Timeout = 200 * time.Millisecond
	var lines []string
	out := memOutput{&lines}
	var shown []string
	rep := Executor{IO: Console{R: runner.Exec{}, Line: func(_, l string) { shown = append(shown, l) }}, Out: out}.RunHost("pi", updplan.Plan{Steps: []updplan.Step{st}})
	if rep.Failed() || !strings.Contains(strings.Join(lines, "\n"), "waiting") || !strings.Contains(strings.Join(shown, "\n"), "waiting") {
		t.Fatalf("%+v\n%q", rep.Results, lines)
	}
}

func TestCancelEndsTheWaitForATurn(t *testing.T) {
	workstationTurn <- struct{}{}
	defer func() { <-workstationTurn }()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	rep := Executor{IO: Console{R: runner.Exec{}}}.RunHostCtx(ctx, "pi", updplan.Plan{Steps: []updplan.Step{workstationStep("true")}})
	if !rep.Cancelled() {
		t.Fatalf("%+v", rep.Results)
	}
}

// 255 is ssh's code only when ssh ran the step.
func TestWorkstationExit255IsTheScriptsOwn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	st := workstationStep("echo x >> ~/runs; exit 255")
	st.Retry = updplan.Retry{Attempts: 3, On: []updplan.RetryOn{updplan.RetryOnTransport}}
	rep := Executor{IO: Console{R: runner.Exec{}}, Sleep: func(time.Duration) {}}.RunHost("pi", updplan.Plan{Steps: []updplan.Step{st}})
	if r := rep.Results[0]; r.Attempts != 1 || r.Exit != 255 || strings.Contains(r.Reason, "transport") || !r.OnWorkstation {
		t.Fatalf("%+v", r)
	}
}

// Nothing runs during a backoff, so another host may.
func TestTheTurnIsFreeDuringABackoff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	st := workstationStep("exit 1")
	st.Retry = updplan.Retry{Attempts: 2, On: []updplan.RetryOn{updplan.RetryOnAny}, Backoff: updplan.Backoff{Initial: time.Second, Factor: 1}}
	free := false
	Executor{IO: Console{R: runner.Exec{}}, Sleep: func(time.Duration) { free = len(workstationTurn) == 0 }}.RunHost("pi", updplan.Plan{Steps: []updplan.Step{st}})
	if !free {
		t.Fatal("the turn was held while sleeping")
	}
}

// A laptop's addresses change mid-run; the restore must still land.
func TestWhichMachineThisIsIsAskedOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	asked := 0
	r := runner.Exec{Local: func(string) bool { asked++; return asked == 1 }}
	Executor{IO: Console{R: laneOnly{e: r}}}.RunHost("me", updplan.Plan{Steps: []updplan.Step{
		{ID: "a", Kind: updplan.KindRun, Run: "true"}, {ID: "b", Kind: updplan.KindRun, Run: "true"},
	}})
	if asked != 1 {
		t.Fatalf("asked %d times", asked)
	}
}

// laneOnly answers which machine a host is and runs nothing.
type laneOnly struct {
	runner.Fake
	e runner.Exec
}

func (l laneOnly) SameMachine(h string) bool { return l.e.SameMachine(h) }

// A cancel reaches an interactive step that has no deadline of its own.
func TestCancelReachesAnInteractiveStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	c := Console{R: ctxOnly{}}
	if err := c.Interactive(ctx, "pi", updplan.Step{Kind: updplan.KindRun}, "sleep 9"); err == nil {
		t.Fatal("not cancelled")
	}
}

type ctxOnly struct{ runner.Fake }

func (ctxOnly) RunInteractiveCtx(ctx context.Context, _ string, _ ...string) error {
	<-ctx.Done()
	return ctx.Err()
}
