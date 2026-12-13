// gship — the deterministic engine behind the /shipit skill. The module root
// stays `go run`-able: `go run github.com/sfc-gh-eraigosa/dotfiles/sdk/gship@<tag> <verb> …`.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/cmd"
)

// exitCode maps an error to the process exit code:
// 0 ok · 1 a gate or rule failed · 2 usage or refused · 3 a signal differs (restore).
func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, cmd.ErrDrift):
		return 3
	case errors.Is(err, cmd.ErrUsage):
		return 2
	default:
		return 1
	}
}

func run(args []string, stderr io.Writer) int {
	root := cmd.NewRootCmd(nil)
	root.SetArgs(args)
	err := root.Execute()
	if err != nil {
		fmt.Fprintf(stderr, "gship: %v\n", err)
	}
	return exitCode(err)
}

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}
