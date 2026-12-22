//go:build unix

package runner

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// detach gives a local batch command what a batch ssh command has: no
// terminal. In its own session the child cannot open /dev/tty, so a step
// that would prompt (git with no credential, sudo without -S) fails at once
// with the same "no terminal" error it gave over ssh, instead of prompting
// on a terminal the TUI holds in raw mode and hanging until its timeout.
//
// The new session is also a process group of its own, which is what lets a
// deadline kill the whole step and not only the `$SHELL -c` wrapper.
func detach(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Cancel = func() error { return killGroup(c) }
}

// killGroup ends c and everything it started: asked first, killed after stopGrace.
// Ending only the wrapper
// shell would leave an install running in a clone the executor is about to
// restore, and let a retry start a second copy beside it.
func killGroup(c *exec.Cmd) error {
	if c.Process == nil {
		return nil
	}
	group := -c.Process.Pid
	if err := syscall.Kill(group, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	for end := time.Now().Add(stopGrace); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if errors.Is(syscall.Kill(group, 0), syscall.ESRCH) {
			return nil
		}
	}
	if err := syscall.Kill(group, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// stopGrace is how long a stopped step has to clean up: git its lock files, a
// package manager its database.
const stopGrace = 5 * time.Second

// foreground hands the terminal to a local interactive command the way a
// shell hands it to a job: the child gets its own process group and that
// group becomes the terminal's foreground one. Ctrl-C then reaches the step
// and not fleet — as it did when ssh -t carried the keystroke to the remote
// — so fleet lives to restore the branch, write the report and go on to the
// next host. The returned func takes the terminal back.
//
// With no terminal on stdin there is nothing to hand over (ssh -t allocates
// no pty in that case either), so the command is detached like a batch one.
func foreground(c *exec.Cmd) func() {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		detach(c)
		return func() {}
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Foreground: true, Ctty: fd}
	c.Cancel = func() error { return killGroup(c) }
	return func() {
		// A process outside the foreground group that calls tcsetpgrp is
		// sent SIGTTOU, which would stop fleet; ignoring it for the one call
		// is what every job-control shell does.
		signal.Ignore(syscall.SIGTTOU)
		defer signal.Reset(syscall.SIGTTOU)
		_ = unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, syscall.Getpgrp())
	}
}
