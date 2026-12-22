package cmd

import (
	"bytes"
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/updexec"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/updplan"
)

// Ctrl-C must stop a step running on this machine, not leave it behind, and must
// not go on to the next host.
func TestInterruptStopsAWorkstationStep(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/sh")
	plan := filepath.Join(home, "fleet.yaml")
	if err := os.WriteFile(plan, []byte(`version: 1
update:
  steps:
    - { id: pre, kind: run, runs_on: workstation, run: "echo x >> started; sleep 1; touch late" }
`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := flagUpdateFile
	flagUpdateFile = plan
	defer func() { flagUpdateFile = old }()
	go func() {
		for range 200 {
			if _, err := os.Stat(filepath.Join(home, "started")); err == nil {
				_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	die := dieOf
	dieOf = context.Cause // the test must outlive it
	defer func() { dieOf = die }()
	opened := &openedLogs{}
	var out bytes.Buffer
	if err := runUpdateWith(&out, []string{"a", "b"}, runner.Exec{}, opened); err == nil {
		t.Fatalf("an interrupted update reported success:\n%s", out.String())
	}
	if strings.Join(opened.hosts, ",") != "a" {
		t.Errorf("logs opened for %q: an empty one hides a host's last real one", opened.hosts)
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(home, "late")); err == nil {
		t.Error("the step outlived the interrupt")
	}
	if b, _ := os.ReadFile(filepath.Join(home, "started")); strings.Count(string(b), "x") != 1 {
		t.Errorf("ran %d times", strings.Count(string(b), "x"))
	}
}

// Exit 92 from a script on this machine is the script's own, not fleet's sudo
// check.
func TestAWorkstationStepsExitCodeIsNotExplainedAsSudo(t *testing.T) {
	rep := updexec.HostReport{Host: "pi", Results: []updexec.Result{{Step: "pre", Status: updexec.Failed, Exit: rcSudoNoCache, Reason: "exit status 92", OnWorkstation: true}}}
	err := bgDoneErr(rep)
	if err == nil || sudoGateFailed(err) || strings.Contains(explainExit(err), "sudo") || !strings.Contains(explainExit(err), "exit status 92") {
		t.Errorf("%v / %s", err, explainExit(err))
	}
	var out bytes.Buffer
	printHostReport(&out, updplan.Plan{}, rep)
	if strings.Contains(out.String(), "sudo") {
		t.Error(out.String())
	}
}

// nohup's promise holds: Notify would switch an ignored SIGHUP back on.
func TestNohupKeepsAnUpdateAlive(t *testing.T) {
	has := func() bool { return slices.Contains(stopSignals(), os.Signal(syscall.SIGHUP)) }
	if signal.Ignored(syscall.SIGHUP) {
		t.Skip("the test itself runs under nohup")
	}
	if !has() {
		t.Error("a closed terminal must stop the update")
	}
	signal.Ignore(syscall.SIGHUP)
	defer func() { // only Notify takes an Ignore back
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGHUP)
		signal.Stop(c)
	}()
	if has() {
		t.Error("SIGHUP was ignored at start")
	}
}

// A preflight that failed here must not hide that the host needs a terminal for
// sudo.
func TestAFailedWorkstationStepDoesNotHideTheSudoGate(t *testing.T) {
	rep := updexec.HostReport{Host: "pi", Results: []updexec.Result{
		{Step: "pre", Status: updexec.Failed, Exit: 1, Reason: "exit status 1", OnWorkstation: true},
		{Step: "sync", Status: updexec.DepFailed},
		{Step: "install", Status: updexec.Failed, Exit: rcSudoNoCache, Reason: "exit status 92"},
	}}
	if err := bgDoneErr(rep); !sudoGateFailed(err) {
		t.Fatalf("%v", err)
	}
}

type openedLogs struct {
	updexec.Discard
	hosts []string
}

func (o *openedLogs) Open(host, header string) (updexec.LineWriter, string) {
	o.hosts = append(o.hosts, host)
	return o.Discard.Open(host, header)
}

func TestAFailedWorkstationStepDoesNotHideAWrongSudoPassword(t *testing.T) {
	err := bgDoneErr(updexec.HostReport{Host: "pi", Results: []updexec.Result{
		{Step: "pre", Status: updexec.Failed, Exit: 1, Reason: "exit status 1", OnWorkstation: true},
		{Step: "install", Status: updexec.Failed, Exit: rcSudoAuth, Reason: "exit status 91"},
	}})
	if got := explainExit(err); !strings.Contains(got, "sudo authentication failed") {
		t.Fatal(got)
	}
}

func TestAFailedWorkstationStepDoesNotHideAFailedInstall(t *testing.T) {
	err := bgDoneErr(updexec.HostReport{Host: "pi", Results: []updexec.Result{
		{Step: "pre", Status: updexec.Failed, Exit: 1, Reason: "exit status 1", OnWorkstation: true},
		{Step: "install", Status: updexec.Failed, Exit: 1, Reason: "exit status 1"},
	}})
	if got := explainExit(err); !strings.Contains(got, "install") || strings.Contains(got, "this machine") {
		t.Fatal(got)
	}
}
