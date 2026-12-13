package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/cmd"
)

func TestExitCodes(t *testing.T) {
	for err, want := range map[error]int{nil: 0, cmd.ErrUsage: 2, cmd.ErrFail: 1, cmd.ErrDrift: 3, fmt.Errorf("x: %w", cmd.ErrDrift): 3, fmt.Errorf("other"): 1} {
		if got := exitCode(err); got != want {
			t.Errorf("%v: %d want %d", err, got, want)
		}
	}
}

func TestRun(t *testing.T) {
	var errb bytes.Buffer
	if code := run([]string{"version"}, &errb); code != 0 {
		t.Fatal(code, errb.String())
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	_ = os.WriteFile(bad, []byte("retry:\n  max: 9\n"), 0o600)
	if code := run([]string{"config", "check", "--file", bad}, &errb); code != 2 || !bytes.Contains(errb.Bytes(), []byte("retry.max")) {
		t.Fatal(code, errb.String())
	}
}
