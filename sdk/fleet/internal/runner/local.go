package runner

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// noLocalEnv is the escape hatch, the sibling of FLEET_NO_MUX: set, every
// host goes over ssh again, the machine fleet runs on included. It is how an
// operator compares the two lanes, or gets the old behaviour back without a
// rebuild.
const noLocalEnv = "FLEET_NO_LOCAL"

// IsLocal reports whether host is the machine fleet itself is running on, as
// far as this Exec was told (Exec.Local). The zero Exec knows of no local
// host, so every caller that does not opt in keeps going over ssh.
func (e Exec) IsLocal(host string) bool {
	return e.workstation || e.Local != nil && os.Getenv(noLocalEnv) == "" && e.Local(host)
}

// SameMachine reports whether host IS this machine, whichever way it is reached:
// FLEET_NO_LOCAL changes the transport, not the machine. Where nothing can tell
// (the zero Exec, WSL) it says no.
func (e Exec) SameMachine(host string) bool { return e.Local != nil && e.Local(host) }

// OnWorkstation is e with every command run in a shell on this machine, for a
// plan step that is about a host but does not run on it. FLEET_NO_LOCAL does
// not apply: such a step has no ssh form.
func (e Exec) OnWorkstation() Runner {
	e.workstation = true
	return e
}

// cmd is the fork between the two transports for every BATCH lane: sshArgs +
// argv for a remote host, the same argv in a local shell for this machine.
//
// A machine reaching itself over ssh gets a session with no window server
// behind it. On macOS that session cannot read the login keychain ("User
// interaction is not allowed"), so a git credential helper that keeps its
// token there has no answer and a private HTTPS remote fails with "could not
// read Username". Running in place gives the step the session the operator
// is actually sitting in.
//
// The local child is detached (see detach): a batch ssh command has no
// terminal, and a local one must not have fleet's either.
func (e Exec) cmd(ctx context.Context, host string, sshArgs, argv []string) *exec.Cmd {
	if e.IsLocal(host) {
		c := newLocalCmd(ctx, argv)
		detach(c)
		return c
	}
	return sshCmd(ctx, append(sshArgs, argv...))
}

// interactiveCmd is cmd for the lane that OWNS the terminal (`ssh -t`). The
// returned func must be called once the command has finished: for a local
// command it takes the terminal back (see foreground); for ssh it is a no-op.
func (e Exec) interactiveCmd(ctx context.Context, host string, argv []string) (*exec.Cmd, func()) {
	if e.IsLocal(host) {
		c := newLocalCmd(ctx, argv)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		return c, foreground(c)
	}
	c := sshCmd(ctx, append(e.interactiveArgs(host), argv...))
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Asked to stop, not killed: ssh -t puts the terminal back only if it gets to
	// exit. WaitDelay kills one that does not. (A local command keeps killGroup.)
	c.Cancel = func() error { return c.Process.Signal(syscall.SIGTERM) }
	return c, func() {}
}

// newLocalCmd runs argv the way sshd would have: the words joined by single
// spaces and handed to the user's shell as one `-c` string, started in the
// home directory. Every script fleet builds is written for exactly that
// contract, so the two transports run the same text.
func newLocalCmd(ctx context.Context, argv []string) *exec.Cmd {
	c := exec.CommandContext(ctx, localShell(), "-c", strings.Join(argv, " "))
	c.Env = localEnv(os.Environ())
	if home, err := os.UserHomeDir(); err == nil {
		c.Dir = home
	}
	return c
}

// gitRepoEnv are the variables that point git at a repository other than the
// one in the working directory. git sets them for a hook or a `rebase -x`
// child; a fleet started from one would otherwise carry them into every
// `cd <repo> && git …` step and run it against the wrong repository — on the
// local host only, since sshd never forwards them.
var gitRepoEnv = map[string]bool{
	"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_INDEX_FILE": true,
	"GIT_OBJECT_DIRECTORY": true, "GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
	"GIT_COMMON_DIR": true, "GIT_NAMESPACE": true, "GIT_PREFIX": true,
}

// localEnv is fleet's own environment minus gitRepoEnv. Everything else is
// kept on purpose: the operator's PATH and session are the point of the
// local lane, and the locale filter exists only for REMOTE hosts that lack
// the operator's locale.
func localEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if key, _, _ := strings.Cut(kv, "="); gitRepoEnv[key] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// localShell is the shell sshd would have started: the user's own. $SHELL is
// the nearest thing to the passwd entry available without cgo.
func localShell() string {
	if s := strings.TrimSpace(os.Getenv("SHELL")); s != "" {
		return s
	}
	return "/bin/sh"
}
