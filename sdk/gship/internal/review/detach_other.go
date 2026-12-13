//go:build !unix

package review

import (
	"os"
	"os/exec"
	"path/filepath"
)

// Detach starts gship again with args and returns its PID without waiting.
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
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

// Alive reports whether a process with this PID can be found.
func Alive(pid int) bool {
	p, err := os.FindProcess(pid)
	return pid > 0 && err == nil && p != nil
}
