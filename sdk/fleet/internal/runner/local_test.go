package runner

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// spySSH counts ssh invocations and swaps each for a harmless `true`, so a
// test can assert "no ssh was started" without one ever dialling out.
func spySSH(t *testing.T) *int {
	t.Helper()
	n := 0
	restore := sshCmd
	sshCmd = func(ctx context.Context, _ []string) *exec.Cmd {
		n++
		return exec.CommandContext(ctx, "true")
	}
	t.Cleanup(func() { sshCmd = restore })
	return &n
}

func onlyMe(host string) bool { return host == "me" }

// The reason this lane exists: fleet must not ssh to the machine it is
// already running on. Every direct lane is exercised against the local host
// and each one has to produce its result from a real local process while the
// ssh spy stays at zero.
func TestALocalHostRunsInPlaceOnEveryDirectLane(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv(noLocalEnv, "")
	ssh := spySSH(t)
	e := Exec{Local: onlyMe}
	ctx := context.Background()

	if out, err := e.Run("me", "echo", "run"); err != nil || out != "run" {
		t.Errorf("Run = %q, %v", out, err)
	}
	if out, err := e.RunStdin("me", "piped\n", "cat"); err != nil || out != "piped" {
		t.Errorf("RunStdin = %q, %v", out, err)
	}
	lines, done := e.RunStreamCtx(ctx, "me", "", "echo stream")
	var got []string
	for l := range lines {
		got = append(got, l)
	}
	if err := <-done; err != nil || strings.Join(got, "|") != "stream" {
		t.Errorf("RunStreamCtx = %q, %v", got, err)
	}
	split, done2 := e.RunSplitStreamCtx(ctx, "me", "", "echo out; echo err >&2")
	var sawOut, sawErr bool
	for l := range split {
		sawOut = sawOut || (l.Text == "out" && !l.Stderr)
		sawErr = sawErr || (l.Text == "err" && l.Stderr)
	}
	if err := <-done2; err != nil || !sawOut || !sawErr {
		t.Errorf("RunSplitStreamCtx out=%v err=%v, %v", sawOut, sawErr, err)
	}
	if res, err := e.RunCtx(ctx, "me", "", "echo ctx; exit 3"); err != nil || res.ExitCode != 3 || strings.TrimSpace(res.Stdout) != "ctx" {
		t.Errorf("RunCtx = %+v, %v", res, err)
	}
	if err := e.RunInteractive("me", "true"); err != nil {
		t.Errorf("RunInteractive: %v", err)
	}
	if err := e.RunInteractiveCtx(ctx, "me", "exit 4"); err == nil {
		t.Error("RunInteractiveCtx must report the local command's failure")
	}

	if *ssh != 0 {
		t.Fatalf("%d ssh invocation(s) for the local host, want 0", *ssh)
	}
}

// The same Exec must keep every OTHER host on ssh: Local is asked per host,
// it is not a mode.
func TestARemoteHostStillGoesOverSSH(t *testing.T) {
	t.Setenv(noLocalEnv, "")
	ssh := spySSH(t)
	e := Exec{Local: onlyMe}
	ctx := context.Background()

	_, _ = e.Run("other", "true")
	_, _ = e.RunStdin("other", "", "true")
	l, d := e.RunStreamCtx(ctx, "other", "", "true")
	for range l {
	}
	if err := <-d; err != nil {
		t.Fatalf("the ssh stand-in failed: %v", err)
	}
	s, d2 := e.RunSplitStreamCtx(ctx, "other", "", "true")
	for range s {
	}
	if err := <-d2; err != nil {
		t.Fatalf("the ssh stand-in failed: %v", err)
	}
	_, _ = e.RunCtx(ctx, "other", "", "true")
	_ = e.RunInteractive("other", "true")
	_ = e.RunInteractiveCtx(ctx, "other", "true")

	if *ssh != 7 {
		t.Fatalf("%d ssh invocation(s) for a remote host, want 7 (one per direct lane)", *ssh)
	}
}

// The relay and the bridge exist to cross a network. Neither may be
// short-circuited, even when the target is this machine.
func TestRelayAndBridgeNeverRunLocally(t *testing.T) {
	t.Setenv(noLocalEnv, "")
	ssh := spySSH(t)
	e := Exec{Local: onlyMe}

	_, _ = e.RunVia("peer", "me", "true")
	l, d := e.RunBridgeCtx(context.Background(), "me", []Forward{{Local: 8080, Remote: 80}})
	for range l {
	}
	if err := <-d; err != nil {
		t.Fatalf("the ssh stand-in failed: %v", err)
	}

	if *ssh != 2 {
		t.Fatalf("%d ssh invocation(s), want 2 (relay + bridge)", *ssh)
	}
}

// sshd starts a command in the user's home, joins the words with spaces and
// hands them to the user's shell as one string. Fleet's scripts are written
// for that contract (`cd <repo> && …` relative to home, `;` and `&&` in the
// text), so the local lane has to honour it exactly.
func TestLocalCommandKeepsTheSSHContract(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv(noLocalEnv, "")
	e := Exec{Local: onlyMe}

	out, err := e.Run("me", "pwd", "-P;", "echo", "a  b")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(home)
	if out != want+"\na b" {
		t.Fatalf("got %q, want the home directory then %q (words joined, then split by the shell)", out, "a b")
	}

	c := newLocalCmd(context.Background(), []string{"true"})
	if c.Env != nil {
		t.Fatal("the local lane must inherit fleet's own environment untouched")
	}
	t.Setenv("SHELL", "")
	if got := filepath.Base(newLocalCmd(context.Background(), nil).Path); got != "sh" {
		t.Fatalf("with no $SHELL the fallback is /bin/sh, got %q", got)
	}
}

// FLEET_NO_LOCAL is the way back to ssh without a rebuild, and the zero Exec
// — every command that never opted in — knows of no local host at all.
func TestLocalIsOptInAndCanBeSwitchedOff(t *testing.T) {
	t.Setenv(noLocalEnv, "")
	if (Exec{}).IsLocal("me") {
		t.Fatal("the zero Exec must treat every host as remote")
	}
	if !(Exec{Local: onlyMe}).IsLocal("me") {
		t.Fatal("Local said yes")
	}

	t.Setenv(noLocalEnv, "1")
	ssh := spySSH(t)
	e := Exec{Local: onlyMe}
	if e.IsLocal("me") {
		t.Fatal(noLocalEnv + " must turn the local lane off")
	}
	_, _ = e.Run("me", "true")
	if *ssh != 1 {
		t.Fatalf("with %s set the local host goes over ssh; got %d ssh invocation(s)", noLocalEnv, *ssh)
	}
}
