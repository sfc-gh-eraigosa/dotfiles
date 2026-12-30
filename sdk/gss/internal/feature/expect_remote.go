package feature

import (
	"context"
	stderrors "errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/errors"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/hookguard"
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

// ownTip is the worker's local branch, the commit a push would send.
func (s *Service) ownTip(ctx context.Context, w registry.Worker) (string, error) {
	return s.gitOut(ctx, w.Worktree, "rev-parse", "refs/heads/"+w.Branch)
}

// checkExpectRemote decides, before checkpoint changes anything, whether it
// may replace origin's copy of the worker's branch, and returns the commit the
// push's lease must name. That is expect, or the worker's own tip when origin
// is already there: an earlier checkpoint pushed it and then failed in its PR
// step, so the caller retries with the id it had, and a push can lose nobody's
// commit. Anywhere else is errors.ErrRemoteMoved.
func (s *Service) checkExpectRemote(ctx context.Context, w registry.Worker, expect string) (string, error) {
	now, err := s.remoteBranch(ctx, w.Worktree, w.Branch)
	if err != nil {
		return "", fmt.Errorf("checkpoint: --expect-remote: %w", err)
	}
	if now == expect {
		return now, nil
	}
	if now != "" {
		if own, err := s.ownTip(ctx, w); err == nil && own == now {
			return now, nil
		}
	}
	return "", fmt.Errorf("checkpoint: %w: expected origin/%s at %s, but %s; nothing was changed",
		errors.ErrRemoteMoved, w.Branch, expect, describeRemote(now))
}

// leaseFlag is the push's --force-with-lease. With a lease from
// checkExpectRemote it names the commit; without one git compares against the
// remote-tracking ref, which checkpoint's own fetch has just moved.
func leaseFlag(branch, lease string) string {
	if lease == "" {
		return "--force-with-lease"
	}
	return "--force-with-lease=" + branch + ":" + lease
}

// pushFailed is the error for a failed push; what names the push in it. With a
// lease from checkExpectRemote it asks origin where the branch is. If it went
// from the lease to the worker's own tip, this push landed and then lost its
// connection: it is done, and the result is nil. If origin was at that tip all
// along, the push was refused here (a pre-push hook) and stays an error, as a
// hooks guard refusal always does. Anywhere else but the lease, somebody else
// pushed: errors.ErrRemoteMoved. Git words that refusal differently
// depending on when the other push landed, so its text alone is not enough.
func (s *Service) pushFailed(ctx context.Context, w registry.Worker, lease, what string, pushErr error, out []byte) error {
	detail := strings.TrimSpace(string(out))
	failed := fmt.Errorf("checkpoint: %s: %w: %s", what, pushErr, detail)
	if lease == "" || stderrors.Is(pushErr, hookguard.ErrOverride) {
		return failed
	}
	where := "it is at another commit now"
	moved := strings.Contains(detail, "(stale info)")
	if now, err := s.remoteBranch(ctx, w.Worktree, w.Branch); err == nil {
		if own, err := s.ownTip(ctx, w); err == nil && own == now && lease != now {
			return nil
		}
		if now != lease {
			moved, where = true, describeRemote(now)
		}
	}
	if !moved {
		return failed
	}
	return fmt.Errorf("checkpoint: %w: expected origin/%s at %s, but %s; nothing was pushed and the PR was not touched (the worktree is already rebased on its base): %w: %s",
		errors.ErrRemoteMoved, w.Branch, lease, where, pushErr, detail)
}

func describeRemote(sha string) string {
	if sha == "" {
		return "origin has no such branch"
	}
	return "it is at " + sha
}
