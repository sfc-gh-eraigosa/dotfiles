package feature

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/errors"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/registry"
)

var fullSHARe = regexp.MustCompile(`\A[0-9a-fA-F]{40}\z`)

// ParseExpectRemote validates the value of `--expect-remote`: a full commit
// id, returned in lower case. Anything shorter, a ref name or an empty value
// (an unset variable in the caller's script) is refused, because a guess at
// what was meant would defeat the check.
func ParseExpectRemote(v string) (string, error) {
	if !fullSHARe.MatchString(v) {
		return "", errors.NewValidationError("--expect-remote",
			fmt.Sprintf("want a full 40-character hex commit id, got %q", v))
	}
	return strings.ToLower(v), nil
}

// remoteBranch asks origin itself where branch is, "" when it is not there.
// The remote-tracking ref cannot answer that: a plain fetch keeps the ref of
// a branch that was deleted on origin.
func (s *Service) remoteBranch(ctx context.Context, worktree, branch string) (string, error) {
	ref := "refs/heads/" + branch
	out, err := s.Git.Run(ctx, "-C", worktree, "ls-remote", "origin", ref)
	if err != nil {
		return "", fmt.Errorf("ls-remote: %w: %s", err, strings.TrimSpace(string(out)))
	}
	// The output may carry stderr lines (ssh notices); take the ref's own.
	for _, line := range strings.Split(string(out), "\n") {
		if sha, name, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok && name == ref {
			return sha, nil
		}
	}
	return "", nil
}

// checkExpectRemote refuses when origin's copy of the worker's branch is not
// at expect. It runs before checkpoint changes anything.
func (s *Service) checkExpectRemote(ctx context.Context, w registry.Worker, expect string) error {
	now, err := s.remoteBranch(ctx, w.Worktree, w.Branch)
	if err != nil {
		return fmt.Errorf("checkpoint: --expect-remote: %w", err)
	}
	if now == expect {
		return nil
	}
	return fmt.Errorf("checkpoint: %w: expected origin/%s at %s, but %s; nothing was changed",
		errors.ErrRemoteMoved, w.Branch, expect, describeRemote(now))
}

// leaseFlag is the push's --force-with-lease. With an expectation it names
// the commit; without one git compares against the remote-tracking ref, which
// checkpoint's own fetch has just moved.
func leaseFlag(branch, expect string) string {
	if expect == "" {
		return "--force-with-lease"
	}
	return "--force-with-lease=" + branch + ":" + expect
}

// movedDuringPush turns a failed push into ErrRemoteMoved when the branch on
// origin left expect after the check above, and returns nil for any other
// failure (a hook, the network). Git words the refusal differently depending
// on when the other push landed, so origin is asked again rather than relying
// on the text alone.
func (s *Service) movedDuringPush(ctx context.Context, w registry.Worker, expect string, pushErr error, out []byte) error {
	if expect == "" {
		return nil
	}
	where := "it is at another commit now"
	moved := strings.Contains(string(out), "(stale info)")
	if now, err := s.remoteBranch(ctx, w.Worktree, w.Branch); err == nil && now != expect {
		// A push that reached origin and then lost its connection also
		// fails, with origin at our own commit: nobody else moved it.
		if own, err := s.gitOut(ctx, w.Worktree, "rev-parse", "refs/heads/"+w.Branch); err != nil || own != now {
			moved, where = true, describeRemote(now)
		}
	}
	if !moved {
		return nil
	}
	return fmt.Errorf("checkpoint: %w: expected origin/%s at %s, but %s; nothing was pushed and the PR was not touched (the worktree is already rebased on its base): %w: %s",
		errors.ErrRemoteMoved, w.Branch, expect, where, pushErr, strings.TrimSpace(string(out)))
}

func describeRemote(sha string) string {
	if sha == "" {
		return "origin has no such branch"
	}
	return "it is at " + sha
}
