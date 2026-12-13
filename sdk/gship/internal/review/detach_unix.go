//go:build unix

package review

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// Detach starts gship again with args in its own session, output to
// logPath, and returns its PID without waiting: the background half of
// `gship review run` (poll with `gship review status`).
func Detach(self string, args []string, dir, logPath string) (int, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o750); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) // #nosec G304 -- gship's own log
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	cmd := exec.Command(self, args...) // #nosec G204 -- re-runs this binary
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, f, f
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

// Alive reports whether a process with this PID exists.
func Alive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }
