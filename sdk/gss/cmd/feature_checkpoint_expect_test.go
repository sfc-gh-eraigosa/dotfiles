package cmd

import (
	"context"
	stderrors "errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/feature"
)

// The whole command, as a process of its own against a local bare origin and a
// stand-in gh: --expect-remote reaches the push, and a branch that moved is
// exit 24 with nothing replaced.
func TestCheckpointExpectRemoteCommand(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, bin, repo := filepath.Join(root, "home"), filepath.Join(root, "bin"), filepath.Join(root, "work")
	bare := filepath.Join(root, "octo", "proj.git")
	for _, d := range []string{home, bin, repo, bare} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(appGH), 0o755); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HOME": home, "PATH": bin + ":" + os.Getenv("PATH"), "GH_LOG": filepath.Join(root, "gh.log"), "GH_HOST": "",
		"GSS_DEFAULTS_USER": "erai", "GSS_GITHUB_HOST": "",
		"GIT_CONFIG_GLOBAL": filepath.Join(home, ".gitconfig"), "GIT_CONFIG_NOSYSTEM": "1",
		"GSS_WORKTREE_ROOT": "", "GSS_REGISTRY_DIR": "",
	} {
		t.Setenv(k, v)
	}
	gcGit(t, bare, "init", "--bare", "-b", "main")
	gcGit(t, repo, "init", "-b", "main")
	gcGit(t, repo, "config", "user.email", "nobody")
	gcGit(t, repo, "config", "user.name", "Person")
	gcGit(t, repo, "config", "url."+bare+".insteadOf", "https://github.com/octo/proj.git")
	gcGit(t, repo, "remote", "add", "origin", "https://github.com/octo/proj.git")
	gcGit(t, repo, "commit", "--allow-empty", "-m", "first")
	gcGit(t, repo, "push", "-u", "origin", "main")
	was := repoPath
	repoPath = repo
	t.Cleanup(func() { repoPath = was })
	ctx := context.Background()
	svc, err := newFeatureService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Start(ctx, feature.StartOpts{Name: "auth"}); err != nil {
		t.Fatal(err)
	}
	w, err := svc.WorkerAdd(ctx, feature.WorkerAddOpts{Feature: "auth", Purpose: "api", Description: "an api"})
	if err != nil {
		t.Fatal(err)
	}
	gcGit(t, w.Worktree, "commit", "--allow-empty", "-m", "one")
	if _, err := svc.Checkpoint(ctx, feature.CheckpointOpts{WorkerRef: w.Ref.String()}); err != nil {
		t.Fatal(err)
	}

	sha := func(dir, ref string) string {
		t.Helper()
		out, err := exec.Command("git", "-C", dir, "rev-parse", ref).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	checkpoint := func(expect string) (string, int) {
		t.Helper()
		p := exec.Command(os.Args[0], "-test.run=^TestCheckpointHelperProcess$")
		p.Env = append(os.Environ(), "GSS_TEST_CHECKPOINT_ARGS=--repo|"+repo+"|--worker|"+w.Ref.String()+"|--expect-remote|"+expect)
		out, err := p.CombinedOutput()
		var ee *exec.ExitError
		if err != nil && !stderrors.As(err, &ee) {
			t.Fatal(err)
		}
		return string(out), p.ProcessState.ExitCode()
	}

	first := sha(bare, w.Branch)
	gcGit(t, w.Worktree, "commit", "--allow-empty", "-m", "two")
	second := sha(w.Worktree, "HEAD")
	if out, code := checkpoint(first); code != 0 || sha(bare, w.Branch) != second {
		t.Fatalf("a matching --expect-remote must push: exit %d\n%s", code, out)
	}

	other := filepath.Join(root, "other")
	gcGit(t, root, "clone", "-q", "-b", w.Branch, bare, other)
	gcGit(t, other, "commit", "--allow-empty", "-m", "theirs")
	gcGit(t, other, "push", "-q", "origin", w.Branch)
	theirs := sha(bare, w.Branch)
	gcGit(t, w.Worktree, "commit", "--allow-empty", "-m", "three")
	out, code := checkpoint(second)
	if code != 24 || !strings.Contains(out, second) || !strings.Contains(out, theirs) {
		t.Errorf("exit %d, want 24 naming both commits\n%s", code, out)
	}
	if got := sha(bare, w.Branch); got != theirs {
		t.Errorf("origin is at %s, their commit %s was replaced", got, theirs)
	}
}
