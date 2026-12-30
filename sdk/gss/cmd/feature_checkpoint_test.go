package cmd

import (
	stderrors "errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestReadBodyFrom(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "body.md")
	if err := os.WriteFile(good, []byte("## What\n\nnew\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.md")
	if err := os.WriteFile(empty, []byte(" \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &cobra.Command{}

	if got, err := readBodyFrom(c, ""); err != nil || got != "" {
		t.Errorf("unset: got %q, %v; want empty, nil", got, err)
	}
	if got, err := readBodyFrom(c, good); err != nil || !strings.Contains(got, "new") {
		t.Errorf("file: got %q, %v", got, err)
	}
	if _, err := readBodyFrom(c, empty); err == nil {
		t.Error("an empty file must be refused, not blank the PR body")
	}
	if _, err := readBodyFrom(c, filepath.Join(dir, "missing.md")); err == nil {
		t.Error("a missing file must be an error")
	}
	c.SetIn(strings.NewReader("from stdin\n"))
	if got, err := readBodyFrom(c, "-"); err != nil || got != "from stdin\n" {
		t.Errorf("stdin: got %q, %v", got, err)
	}
}

func TestCheckpointBodyFlagsRegistered(t *testing.T) {
	for _, name := range []string{"body-from", "refresh-body", "expect-remote"} {
		if featureCheckpointCmd.Flags().Lookup(name) == nil {
			t.Errorf("checkpoint has no --%s flag", name)
		}
	}
}

// TestCheckpointHelperProcess is not a test: TestCheckpointExpectRemoteUsage
// runs it as the gss binary.
func TestCheckpointHelperProcess(t *testing.T) {
	args := os.Getenv("GSS_TEST_CHECKPOINT_ARGS")
	if args == "" {
		t.Skip("helper process")
	}
	rootCmd.SetArgs(append([]string{"feature", "checkpoint"}, strings.Split(args, "|")...))
	Execute()
}

// A value or a combination checkpoint cannot honour ends the command before it
// reads the registry or runs git (HOME and the directory are empty here).
func TestCheckpointExpectRemoteUsage(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for name, c := range map[string]struct {
		args, want string
		code       int
	}{
		"short":  {"--expect-remote=abc1234", "40-character", 17},
		"empty":  {"--expect-remote=", "40-character", 17},
		"branch": {"--expect-remote|main", "40-character", 17},
		"auto":   {"--auto|--expect-remote|" + sha, "--auto does not take --expect-remote", 1},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			p := exec.Command(os.Args[0], "-test.run=^TestCheckpointHelperProcess$")
			p.Dir = dir
			p.Env = append(os.Environ(), "HOME="+dir, "XDG_CONFIG_HOME="+dir, "GSS_TEST_CHECKPOINT_ARGS="+c.args)
			out, err := p.CombinedOutput()
			var ee *exec.ExitError
			if !stderrors.As(err, &ee) || ee.ExitCode() != c.code {
				t.Fatalf("err = %v, want exit %d\n%s", err, c.code, out)
			}
			if !strings.Contains(string(out), c.want) {
				t.Errorf("output lacks %q:\n%s", c.want, out)
			}
		})
	}
}
