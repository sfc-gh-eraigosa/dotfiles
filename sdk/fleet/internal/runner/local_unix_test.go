//go:build unix

package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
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

	t.Setenv("SHELL", "")
	if got := filepath.Base(newLocalCmd(context.Background(), nil).Path); got != "sh" {
		t.Fatalf("with no $SHELL the fallback is /bin/sh, got %q", got)
	}
}

// git points a hook or a `rebase -x` child at its repository through the
// environment. A fleet started from one must not carry that into a step's
// `cd <repo> && git …`, or the local host alone runs it against the wrong
// repository. Everything else — PATH above all — is the point of the lane.
func TestLocalCommandDropsGitRepositoryPointersOnly(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv(noLocalEnv, "")
	t.Setenv("GIT_DIR", "/elsewhere/.git")
	t.Setenv("GIT_WORK_TREE", "/elsewhere")
	t.Setenv("GIT_INDEX_FILE", "/elsewhere/index")
	t.Setenv("FLEET_TEST_KEPT", "yes")
	out, err := (Exec{Local: onlyMe}).Run("me", `echo "[${GIT_DIR}${GIT_WORK_TREE}${GIT_INDEX_FILE}]" "$FLEET_TEST_KEPT" "${PATH:+path}"`)
	if err != nil || out != "[] yes path" {
		t.Fatalf("got %q, %v; want the git pointers gone and the rest kept", out, err)
	}
}

// A batch ssh command has no terminal, so a step that needs one fails at
// once. The local lane has to give the same answer: with fleet's terminal
// still attached, a credential prompt would appear on a screen the TUI holds
// in raw mode and the step would hang until its timeout.
func TestLocalBatchCommandHasNoTerminal(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv(noLocalEnv, "")
	out, err := (Exec{Local: onlyMe}).Run("me", "if (: </dev/tty) 2>/dev/null; then echo tty; else echo none; fi")
	if err != nil || out != "none" {
		t.Fatalf("got %q, %v; a local batch command must not be able to open /dev/tty", out, err)
	}
}

// A deadline has to stop the STEP, not just the `$SHELL -c` wrapper around
// it: a survivor keeps writing to a clone the executor is about to restore,
// and a retry would start a second copy beside it.
func TestADeadlineKillsEverythingTheLocalStepStarted(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv(noLocalEnv, "")
	pidFile := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The grandchild is a separate process the wrapper waits on.
	lines, done := (Exec{Local: onlyMe}).RunStreamCtx(ctx, "me", "",
		"sh -c 'echo $$ > "+Quote(pidFile)+"; echo started; exec sleep 60' ; echo unreachable")
	for l := range lines {
		if l == "started" {
			cancel()
		}
	}
	<-done //nolint:errcheck // the kill is the expected outcome
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if syscall.Kill(pid, 0) != nil {
			return // gone
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("the step's child (pid %d) outlived the deadline", pid)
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

// A stopped step gets to clean up, and one that will not stop is killed anyway.
func TestAStoppedStepIsAskedFirst(t *testing.T) {
	for name, script := range map[string]string{
		"cleans up":  "trap 'rm lock; exit 1' TERM; touch lock; sleep 30 & wait",
		"ignores it": "trap '' TERM; touch stubborn; sleep 30; touch late",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := exec.CommandContext(ctx, "/bin/sh", "-c", script)
			c.Dir = dir
			detach(c)
			if err := c.Start(); err != nil {
				t.Fatal(err)
			}
			for range 200 {
				if e, _ := os.ReadDir(dir); len(e) > 0 {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			start := time.Now()
			cancel()
			if c.Wait() == nil {
				t.Error("a stopped step succeeded")
			}
			if took := time.Since(start); took > stopGrace+5*time.Second {
				t.Errorf("took %s", took)
			}
			if _, err := os.Stat(filepath.Join(dir, "lock")); err == nil {
				t.Error("killed before it could remove its lock")
			}
			gone := false // a killed child is a zombie until init collects it
			for end := time.Now().Add(3 * time.Second); !gone && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				gone = syscall.Kill(-c.Process.Pid, 0) == syscall.ESRCH
			}
			if !gone {
				t.Error("something is still running")
			}
		})
	}
}
