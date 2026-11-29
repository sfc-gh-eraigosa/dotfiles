package runner

import (
	"context"
	"os"
	"os/exec"
	"strings"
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
	return e.Local != nil && os.Getenv(noLocalEnv) == "" && e.Local(host)
}

// cmd is the one fork between the two transports: sshArgs + argv for a
// remote host, the same argv in a local shell for this machine.
//
// A machine reaching itself over ssh gets a session with no window server
// behind it. On macOS that session cannot read the login keychain ("User
// interaction is not allowed"), so git's osxkeychain helper has no answer
// and a private HTTPS remote fails with "could not read Username". It also
// gets sshd's bare PATH. Running in place gives the step the session the
// operator is actually sitting in.
func (e Exec) cmd(ctx context.Context, host string, sshArgs, argv []string) *exec.Cmd {
	if e.IsLocal(host) {
		return localCmd(ctx, argv)
	}
	return sshCmd(ctx, append(sshArgs, argv...))
}

// localCmd is a var for the same reason sshCmd is: a test swaps in a spy
// and asserts what would have run.
var localCmd = newLocalCmd

// newLocalCmd runs argv the way sshd would have: the words joined by single
// spaces and handed to the user's shell as one `-c` string, started in the
// home directory. Every script fleet builds is written for exactly that
// contract, so the two transports run the same text. The environment is
// fleet's own, deliberately: no locale filter (that exists for REMOTE hosts
// missing the operator's locale) and nothing else removed.
func newLocalCmd(ctx context.Context, argv []string) *exec.Cmd {
	c := exec.CommandContext(ctx, localShell(), "-c", strings.Join(argv, " "))
	if home, err := os.UserHomeDir(); err == nil {
		c.Dir = home
	}
	return c
}

// localShell is the shell sshd would have started: the user's own. $SHELL is
// the nearest thing to the passwd entry available without cgo.
func localShell() string {
	if s := strings.TrimSpace(os.Getenv("SHELL")); s != "" {
		return s
	}
	return "/bin/sh"
}
