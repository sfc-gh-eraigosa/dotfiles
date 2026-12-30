package feature_test

import (
	"context"
	stderrors "errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/errors"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/feature"
	ghfake "github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/gh/fake"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/git"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/hookguard"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/registry"
)

const erBranch = "feature/auth/erai/api"

// recordingRunner runs real git, keeps every call, and lets a test act right
// before a chosen subcommand runs.
type recordingRunner struct {
	inner  git.Runner
	calls  [][]string
	before func(sub string)
	after  func(sub string, out []byte, err error) ([]byte, error)
}

// Run implements git.Runner. gss composes calls as ("-C", dir, sub, …).
func (r *recordingRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	call := append([]string{name}, args...)
	r.calls = append(r.calls, call)
	if r.before != nil && len(call) > 2 {
		r.before(call[2])
	}
	out, err := r.inner.Run(ctx, name, args...)
	if r.after != nil && len(call) > 2 {
		return r.after(call[2], out, err)
	}
	return out, err
}

func (r *recordingRunner) ran(sub string) []string {
	for _, c := range r.calls {
		if len(c) > 2 && c[2] == sub {
			return c
		}
	}
	return nil
}

// expectEnv is a pushed worker with one unpushed local commit, whose base has
// moved on (so a checkpoint really rebases), and a second clone of origin.
type expectEnv struct {
	*gcEnv
	wt, other, origin string
	seen              string // where origin's branch was when the caller looked
	run               *recordingRunner
}

func newExpectEnv(t *testing.T, withPR bool) *expectEnv {
	t.Helper()
	// gss runs git with the process environment: give rebase an identity and
	// keep this machine's git config and hooks out of it.
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "gss-test",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "gss-test",
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null",
	} {
		t.Setenv(k, v)
	}
	g := newGCEnv(t)
	e := &expectEnv{gcEnv: g, origin: filepath.Join(filepath.Dir(g.main), "origin.git"),
		other: filepath.Join(filepath.Dir(g.main), "other")}
	e.wt = g.addWorker("api", "main", 7, "draft", "OPEN")
	if !withPR {
		require.NoError(t, g.store.Update(func(r *registry.Registry) error {
			r.Features[0].Workers[0].PRURL, r.Features[0].Workers[0].PRState = "", ""
			return nil
		}))
		g.gh = ghfake.NewClient()
		g.svc.GH = g.gh
	}
	e.seen = e.remote(erBranch)
	e.commit(e.wt, "local.txt")
	e.commit(g.main, "base.txt")
	gitIn(t, g.main, "push", "origin", "main")
	gitIn(t, filepath.Dir(g.main), "clone", "-q", e.origin, e.other)
	gitIn(t, e.other, "checkout", "-q", erBranch)
	e.run = &recordingRunner{inner: git.NewSystemRunner()}
	g.svc.Git = e.run
	return e
}

func (e *expectEnv) commit(dir, file string) string {
	e.t.Helper()
	require.NoError(e.t, os.WriteFile(filepath.Join(dir, file), []byte(file), 0o644))
	gitIn(e.t, dir, "add", file)
	gitIn(e.t, dir, "commit", "-m", file)
	return gitIn(e.t, dir, "rev-parse", "HEAD")
}

// remote is where branch is on origin, or "" when it is not there.
func (e *expectEnv) remote(branch string) string {
	e.t.Helper()
	return gitIn(e.t, e.origin, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch)
}

// otherPush is somebody else pushing a commit to the worker's branch.
func (e *expectEnv) otherPush() string {
	e.t.Helper()
	sha := e.commit(e.other, "theirs.txt")
	gitIn(e.t, e.other, "push", "-q", "origin", erBranch)
	return sha
}

func (e *expectEnv) checkpoint(expect string) (feature.CheckpointResult, error) {
	return e.svc.Checkpoint(context.Background(), feature.CheckpointOpts{WorkerRef: "auth/erai/api", ExpectRemote: expect})
}

// assertGHUntouched fails if checkpoint created or edited a PR.
func (e *expectEnv) assertGHUntouched() {
	e.t.Helper()
	for _, c := range e.gh.Calls() {
		if c.Verb == ghfake.VerbPRCreate || c.Verb == ghfake.VerbPREdit {
			e.t.Errorf("a refused checkpoint must not write to GitHub: %+v", c)
		}
	}
}

func assertNames(t *testing.T, err error, wants ...string) {
	t.Helper()
	require.Error(t, err)
	if !stderrors.Is(err, errors.ErrRemoteMoved) {
		t.Fatalf("err = %v; want ErrRemoteMoved", err)
	}
	for _, w := range wants {
		assert.Contains(t, err.Error(), w)
	}
}

// eachPath runs f for both ways checkpoint pushes: updating a PR and opening
// the first one.
func eachPath(t *testing.T, f func(t *testing.T, e *expectEnv)) {
	for name, withPR := range map[string]bool{"update": true, "create": false} {
		t.Run(name, func(t *testing.T) { f(t, newExpectEnv(t, withPR)) })
	}
}

func TestCheckpoint_ExpectRemoteMatches(t *testing.T) {
	eachPath(t, func(t *testing.T, e *expectEnv) {
		_, err := e.checkpoint(e.seen)
		require.NoError(t, err)
		head := gitIn(t, e.wt, "rev-parse", "HEAD")
		assert.Equal(t, head, e.remote(erBranch), "the rebased commit is on origin")
		assert.Contains(t, strings.Join(e.run.ran("push"), " "), "--force-with-lease="+erBranch+":"+e.seen)
		// The next one expects what this one left. With new local work, the old
		// id is refused.
		e.commit(e.wt, "more.txt")
		_, err = e.checkpoint(e.seen)
		assertNames(t, err, e.seen, head)
		_, err = e.checkpoint(strings.ToUpper(head))
		require.NoError(t, err)
	})
}

// Somebody pushed before the checkpoint: refused before the rebase.
func TestCheckpoint_ExpectRemoteMovedBeforeFetch(t *testing.T) {
	eachPath(t, func(t *testing.T, e *expectEnv) {
		theirs := e.otherPush()
		before := gitIn(t, e.wt, "rev-parse", "HEAD")
		_, err := e.checkpoint(e.seen)
		assertNames(t, err, e.seen, theirs, "nothing was changed")
		assert.Equal(t, theirs, e.remote(erBranch))
		assert.Equal(t, before, gitIn(t, e.wt, "rev-parse", "HEAD"), "not rebased")
		if c := e.run.ran("rebase"); c != nil {
			t.Errorf("must refuse before the rebase, ran %v", c)
		}
		e.assertGHUntouched()
	})
}

// The branch is gone from origin, while the worktree still has the
// remote-tracking ref a plain fetch leaves behind.
func TestCheckpoint_ExpectRemoteBranchMissing(t *testing.T) {
	eachPath(t, func(t *testing.T, e *expectEnv) {
		gitIn(t, e.origin, "update-ref", "-d", "refs/heads/"+erBranch)
		before := gitIn(t, e.wt, "rev-parse", "HEAD")
		_, err := e.checkpoint(e.seen)
		assertNames(t, err, e.seen, "no such branch", "nothing was changed")
		assert.Equal(t, "", e.remote(erBranch), "not recreated")
		assert.Equal(t, before, gitIn(t, e.wt, "rev-parse", "HEAD"), "not rebased")
		e.assertGHUntouched()
	})
}

// Somebody pushes between the fetch and the push: git's lease refuses it.
func TestCheckpoint_ExpectRemoteMovedBetweenFetchAndPush(t *testing.T) {
	eachPath(t, func(t *testing.T, e *expectEnv) {
		var theirs string
		e.run.before = func(sub string) {
			if sub == "push" && theirs == "" {
				theirs = e.otherPush()
			}
		}
		_, err := e.checkpoint(e.seen)
		assertNames(t, err, e.seen, theirs, "nothing was pushed")
		assert.Equal(t, theirs, e.remote(erBranch), "their commit survives")
		e.assertGHUntouched()
	})
}

// The same, but even the worktree's own remote-tracking ref already knows
// their commit. A bare --force-with-lease would replace it.
func TestCheckpoint_ExpectRemoteTrackingRefRefreshed(t *testing.T) {
	eachPath(t, func(t *testing.T, e *expectEnv) {
		var theirs string
		e.run.before = func(sub string) {
			if sub == "push" && theirs == "" {
				theirs = e.otherPush()
				gitIn(t, e.wt, "fetch", "-q", "origin")
			}
		}
		_, err := e.checkpoint(e.seen)
		assertNames(t, err, e.seen, theirs)
		assert.Equal(t, theirs, e.remote(erBranch), "their commit survives")
	})
}

// Somebody pushes while git push itself runs (from inside the pre-push hook):
// git's own check has passed and origin refuses, with another message.
func TestCheckpoint_ExpectRemoteMovedDuringPush(t *testing.T) {
	eachPath(t, func(t *testing.T, e *expectEnv) {
		theirs := e.commit(e.other, "theirs.txt")
		hook := "#!/bin/sh\nunset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_PREFIX\n" +
			"exec git -C '" + e.other + "' push -q origin " + erBranch + "\n"
		hooks := filepath.Join(e.main, ".git", "hooks")
		require.NoError(t, os.MkdirAll(hooks, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(hooks, "pre-push"), []byte(hook), 0o755))
		_, err := e.checkpoint(e.seen)
		assertNames(t, err, e.seen, theirs, "nothing was pushed")
		assert.Equal(t, theirs, e.remote(erBranch), "their commit survives")
		e.assertGHUntouched()
	})
}

// A push refused for another reason (here a hook) is not reported as a moved
// branch.
func TestCheckpoint_ExpectRemoteOtherPushFailure(t *testing.T) {
	eachPath(t, func(t *testing.T, e *expectEnv) {
		hooks := filepath.Join(e.main, ".git", "hooks")
		require.NoError(t, os.MkdirAll(hooks, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(hooks, "pre-push"), []byte("#!/bin/sh\necho blocked-by-hook\nexit 1\n"), 0o755))
		_, err := e.checkpoint(e.seen)
		require.Error(t, err)
		assert.False(t, stderrors.Is(err, errors.ErrRemoteMoved), err)
		assert.Contains(t, err.Error(), "blocked-by-hook")
		assert.Equal(t, e.seen, e.remote(erBranch))
	})
}

func TestCheckpoint_ExpectRemoteInvalid(t *testing.T) {
	e := newExpectEnv(t, true)
	for _, bad := range []string{"abc1234", "main", e.seen + "0", e.seen[:39] + "g", " " + e.seen, e.seen + "\n", "--force"} {
		_, err := e.checkpoint(bad)
		require.Error(t, err)
		assert.True(t, stderrors.Is(err, errors.ErrInvalidIdent), bad, err)
	}
	if _, err := feature.ParseExpectRemote(""); err == nil {
		t.Error("an empty value must be refused, not read as no expectation")
	}
	assert.Empty(t, e.run.calls, "refused before any git call")
}

// Without the flag nothing changes: the same git calls, no question to
// origin, the bare lease.
func TestCheckpoint_WithoutExpectRemoteUnchanged(t *testing.T) {
	want := map[bool][]string{
		true:  {"push", "--force-with-lease", "origin", erBranch},
		false: {"push", "--force-with-lease", "--set-upstream", "origin", erBranch},
	}
	for withPR, push := range want {
		e := newExpectEnv(t, withPR)
		_, err := e.checkpoint("")
		require.NoError(t, err)
		assert.Equal(t, push, e.run.ran("push")[2:])
		if c := e.run.ran("ls-remote"); c != nil {
			t.Errorf("unexpected %v", c)
		}
	}
	// And a refused push still reads as it did.
	e := newExpectEnv(t, true)
	e.run.before = func(sub string) {
		if sub == "push" {
			e.run.before = nil
			e.otherPush()
		}
	}
	_, err := e.checkpoint("")
	require.Error(t, err)
	assert.False(t, stderrors.Is(err, errors.ErrRemoteMoved))
	assert.True(t, strings.HasPrefix(err.Error(), "checkpoint: force-push: exit status 1: "), err)
	var ee *exec.ExitError
	assert.True(t, stderrors.As(err, &ee))
}

// failPRStep makes the next GitHub write of a checkpoint fail, after its push.
func (e *expectEnv) failPRStep(withPR bool) {
	verb := ghfake.VerbPRCreate
	if withPR {
		verb = ghfake.VerbPREdit
	}
	e.gh.ScriptError(verb, stderrors.New("github is down"))
}

// eachRetry gives f a worker whose first checkpoint pushed and then failed in
// its PR step, so only gss moved the branch; pushed is where it left it.
func eachRetry(t *testing.T, f func(t *testing.T, e *expectEnv, pushed string)) {
	for name, withPR := range map[string]bool{"PREdit": true, "PRCreate": false} {
		t.Run(name, func(t *testing.T) {
			e := newExpectEnv(t, withPR)
			e.failPRStep(withPR)
			_, err := e.checkpoint(e.seen)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "github is down")
			pushed := gitIn(t, e.wt, "rev-parse", "HEAD")
			assert.Equal(t, pushed, e.remote(erBranch), "the first checkpoint did push")
			e.run.calls = nil
			f(t, e, pushed)
		})
	}
}

// The caller retries with the id it had: the branch is at the worker's own
// tip, so there is nobody's commit to lose.
func TestCheckpoint_ExpectRemoteRetryAfterFailedPRStep(t *testing.T) {
	eachRetry(t, func(t *testing.T, e *expectEnv, pushed string) {
		res, err := e.checkpoint(e.seen)
		require.NoError(t, err)
		assert.True(t, res.PRURL != "", "the PR step ran")
		assert.Equal(t, pushed, e.remote(erBranch))
	})
}

// The same with main moved on, so the retry rebases and really pushes.
func TestCheckpoint_ExpectRemoteRetryRebasesAgain(t *testing.T) {
	eachRetry(t, func(t *testing.T, e *expectEnv, pushed string) {
		e.commit(e.main, "base2.txt")
		gitIn(t, e.main, "push", "origin", "main")
		_, err := e.checkpoint(e.seen)
		require.NoError(t, err)
		head := gitIn(t, e.wt, "rev-parse", "HEAD")
		assert.False(t, head == pushed, "rebased again")
		assert.Equal(t, head, e.remote(erBranch))
		assert.Contains(t, strings.Join(e.run.ran("push"), " "), "--force-with-lease="+erBranch+":"+pushed)
	})
}

// On a retry, a commit that is neither the caller's nor the worker's still
// refuses.
func TestCheckpoint_ExpectRemoteRetryThirdCommit(t *testing.T) {
	eachRetry(t, func(t *testing.T, e *expectEnv, pushed string) {
		gitIn(t, e.other, "pull", "-q", "--rebase", "origin", erBranch)
		gitIn(t, e.other, "reset", "-q", "--hard", "origin/"+erBranch)
		theirs := e.otherPush()
		_, err := e.checkpoint(e.seen)
		assertNames(t, err, e.seen, theirs, "nothing was changed")
		assert.Equal(t, theirs, e.remote(erBranch))
		assert.Equal(t, pushed, gitIn(t, e.wt, "rev-parse", "HEAD"))
	})
}

// A commit that lands between the check and the push of such a retry is
// refused by the lease, which names the tip the check found.
func TestCheckpoint_ExpectRemoteRetryMovedBeforePush(t *testing.T) {
	eachRetry(t, func(t *testing.T, e *expectEnv, pushed string) {
		e.commit(e.main, "base2.txt")
		gitIn(t, e.main, "push", "origin", "main")
		gitIn(t, e.other, "fetch", "-q", "origin")
		gitIn(t, e.other, "reset", "-q", "--hard", "origin/"+erBranch)
		var theirs string
		e.run.before = func(sub string) {
			if sub == "push" && theirs == "" {
				theirs = e.otherPush()
			}
		}
		_, err := e.checkpoint(e.seen)
		assertNames(t, err, pushed, theirs, "nothing was pushed")
		assert.Equal(t, theirs, e.remote(erBranch), "their commit survives")
	})
}

// A push that reached origin and then lost its connection is done: the PR
// step still runs. Without the flag it stays the failure it was.
func TestCheckpoint_ExpectRemotePushLandedButDropped(t *testing.T) {
	eachPath(t, func(t *testing.T, e *expectEnv) {
		dropped := stderrors.New("exit status 128")
		e.run.after = func(sub string, out []byte, err error) ([]byte, error) {
			if sub == "push" && err == nil {
				return []byte("the remote end hung up unexpectedly"), dropped
			}
			return out, err
		}
		res, err := e.checkpoint(e.seen)
		require.NoError(t, err)
		assert.Equal(t, gitIn(t, e.wt, "rev-parse", "HEAD"), e.remote(erBranch))
		assert.True(t, res.PRURL != "", "the PR step ran")
		wrote := false
		for _, c := range e.gh.Calls() {
			wrote = wrote || c.Verb == ghfake.VerbPRCreate || c.Verb == ghfake.VerbPREdit
		}
		assert.True(t, wrote, "the PR was written")

		_, err = e.checkpoint("")
		assert.True(t, stderrors.Is(err, dropped), "without the flag", err)
	})
}

// ghWrites counts the checkpoint's attempts to create or edit a PR.
func (e *expectEnv) ghWrites() int {
	n := 0
	for _, c := range e.gh.Calls() {
		if c.Verb == ghfake.VerbPRCreate || c.Verb == ghfake.VerbPREdit {
			n++
		}
	}
	return n
}

// Origin already at the worker's tip is not a pass for a push the hooks guard
// refuses: the refusal stays an error and the PR is left alone.
func TestCheckpoint_ExpectRemoteRetryGuardRefusal(t *testing.T) {
	eachRetry(t, func(t *testing.T, e *expectEnv, pushed string) {
		global := filepath.Join(filepath.Dir(e.main), "gitconfig")
		require.NoError(t, os.WriteFile(global, []byte("[core]\n\thooksPath = "+filepath.Join(filepath.Dir(e.main), "global-hooks")+"\n"), 0o600))
		t.Setenv("GIT_CONFIG_GLOBAL", global)
		gitIn(t, e.main, "config", "--local", "core.hooksPath", "elsewhere")
		e.svc.Git = hookguard.Runner{Inner: e.run}
		writes := e.ghWrites()
		_, err := e.checkpoint(e.seen)
		require.Error(t, err)
		assert.True(t, stderrors.Is(err, hookguard.ErrOverride), err)
		assert.False(t, stderrors.Is(err, errors.ErrRemoteMoved), err)
		assert.Equal(t, writes, e.ghWrites(), "PR untouched")
		assert.Equal(t, pushed, e.remote(erBranch))
	})
}

// The same for a pre-push hook that refuses, which git runs even when origin
// is already up to date.
func TestCheckpoint_ExpectRemoteRetryHookRefusal(t *testing.T) {
	eachRetry(t, func(t *testing.T, e *expectEnv, pushed string) {
		hooks := filepath.Join(e.main, ".git", "hooks")
		require.NoError(t, os.MkdirAll(hooks, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(hooks, "pre-push"), []byte("#!/bin/sh\necho blocked-by-hook\nexit 1\n"), 0o755))
		writes := e.ghWrites()
		_, err := e.checkpoint(e.seen)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "blocked-by-hook")
		assert.False(t, stderrors.Is(err, errors.ErrRemoteMoved), err)
		assert.Equal(t, writes, e.ghWrites(), "PR untouched")
		assert.Equal(t, pushed, e.remote(erBranch))
	})
}
