//go:build !unix

package runner

import "os/exec"

// detach and foreground are the unix job-control halves of the local lane;
// elsewhere the command simply runs as a plain child.
func detach(*exec.Cmd) {}

func foreground(*exec.Cmd) func() { return func() {} }
