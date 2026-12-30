package feature

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/errors"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/gh"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/hookguard"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/identity"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/provenance"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/registry"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/stack"
)

// CheckpointOpts configures `feature checkpoint`.
type CheckpointOpts struct {
	WorkerRef string // feature/user/purpose[-suffix]
	// Body, when non-empty, replaces the PR body's free-form prose (the
	// text outside the gss-managed sections). The stack and feature-notes
	// sections are re-rendered as on every checkpoint. `--body-from <file>`.
	Body string
	// RefreshBody replaces the prose with WORKER.md's Goal and notes again,
	// the same text a new PR is seeded with. `--refresh-body`.
	RefreshBody bool
	// ExpectRemote, when non-empty, is the full commit id origin's copy of
	// the branch must be at. Checkpoint refuses (errors.ErrRemoteMoved) before
	// changing anything if it is not, and the push carries the same id as its
	// lease, so git refuses a commit that lands in between. `--expect-remote`.
	ExpectRemote string
}

// CheckpointResult reports the outcome.
type CheckpointResult struct {
	Ref     string
	PRURL   string
	PRState string
	Created bool // PR was created (vs edited)
}

// Checkpoint fetches + rebases the worker on its base, renders the PR body
// (with the stack section), and either opens a draft PR (first time) or
// force-pushes + edits the existing PR, then records PR state in the
// registry (design.md → "gss feature checkpoint"). A rebase conflict is
// aborted cleanly and surfaced as errors.ErrRebaseConflict.
//
// Deliberately NOT approval-token gated (reversal of the dotfiles#331 fix,
// dotfiles#341): checkpoint only ever creates or updates a DRAFT PR — it
// never merges and never flips a PR to ready-for-review on its own — so it
// carries none of the risk `pr --ready` / `merged` / `restack` / classic
// `push`/`pr` do, and gating it identically forced a human-minted token on
// every routine WIP push. An agent working alone cannot legitimately mint
// that token itself (self-minting defeats the control rather than
// satisfying it, per the skill's own documented threat model), so the gate
// either did nothing (an agent minted it anyway) or blocked all routine
// progress outright when a stricter harness policy correctly refused to let
// it self-authorize. See design.md → "Approval token handshake" for the
// current, narrower scope.
func (s *Service) Checkpoint(ctx context.Context, opts CheckpointOpts) (CheckpointResult, error) {
	ref, err := identity.ParseWorkerRef(opts.WorkerRef)
	if err != nil {
		return CheckpointResult{}, err
	}
	reg, err := s.Store.Load()
	if err != nil {
		return CheckpointResult{}, err
	}
	fi, wi := findWorker(reg, ref)
	if fi < 0 {
		return CheckpointResult{}, fmt.Errorf("%w: no such worker %q", errors.ErrInvalidIdent, opts.WorkerRef)
	}

	return s.runCheckpoint(ctx, ref, reg, fi, wi, opts)
}

// runCheckpoint does the actual rebase+push+PR work, shared by Checkpoint
// (above) and AutoCheckpoint (auto.go), which have already resolved
// ref/reg/fi/wi themselves.
func (s *Service) runCheckpoint(ctx context.Context, ref identity.WorkerRef, reg registry.Registry, fi, wi int, opts CheckpointOpts) (CheckpointResult, error) {
	if opts.Body != "" && opts.RefreshBody {
		return CheckpointResult{}, fmt.Errorf("checkpoint: --body-from and --refresh-body are exclusive")
	}
	expect := ""
	if opts.ExpectRemote != "" {
		var err error
		if expect, err = ParseExpectRemote(opts.ExpectRemote); err != nil {
			return CheckpointResult{}, err
		}
	}
	feat := reg.Features[fi]
	w := feat.Workers[wi]
	base := w.BaseBranch

	if out, err := s.Git.Run(ctx, "-C", w.Worktree, "fetch", "origin"); err != nil {
		return CheckpointResult{}, fmt.Errorf("checkpoint: fetch: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if expect != "" {
		if err := s.checkExpectRemote(ctx, w, expect); err != nil {
			return CheckpointResult{}, err
		}
	}
	if out, err := s.gitRebase(ctx, w.Worktree, nil, "origin/"+base); err != nil {
		_, _ = s.Git.Run(ctx, "-C", w.Worktree, "rebase", "--abort") // clean abort; user resolves
		return CheckpointResult{}, fmt.Errorf("%w: rebase onto origin/%s: %s", errors.ErrRebaseConflict, base, strings.TrimSpace(string(out)))
	}

	// Title: the description recorded by `worker add --description` (the
	// same line WORKER.md carries), so the PR reads like its commit subject
	// rather than a "<feature>: <purpose>" label. The label remains the
	// fallback for a worker added without one.
	title := strings.TrimSpace(w.Description)
	if title == "" {
		title = fmt.Sprintf("%s: %s", ref.Feature, ref.Purpose)
	}

	// Adopt-existing-PR: a registry row may have no pr_url yet an open PR
	// already exists on GitHub for this head branch (opened on another
	// machine, or the url was never recorded). Taking the create path then
	// fails with "a pull request for branch ... already exists" and drops the
	// commit on the floor. So before creating, look for an open PR on the head
	// branch and, if found, adopt its url/state here so we fall through to the
	// update path (push + edit) and the commit actually reaches the PR.
	if w.PRURL == "" {
		if existing, ok := openPRForBranch(ctx, s.GH, w.Branch); ok {
			w.PRURL = existing.URL
			w.PRState = observedPRState(existing)
		}
	}

	// Body is composed after adoption so an adopted PR's existing text is
	// preserved rather than overwritten on the first checkpoint that finds it.
	// A brand-new PR is seeded from WORKER.md (Goal + Decisions & notes)
	// instead, so the author's notes reach reviewers without a second edit.
	notes := s.featureNotes(feat.Name)
	existing := s.currentPRBody(ctx, w.PRURL)
	if w.PRURL == "" {
		existing = s.workerProse(w)
	}
	// A body refresh is the only way prose already on GitHub is replaced:
	// an explicit file, or WORKER.md read again. Without one the PR's text
	// is kept (the rule above).
	switch {
	case strings.TrimSpace(opts.Body) != "":
		existing = opts.Body
	case opts.RefreshBody:
		if prose := s.workerProse(w); prose != "" {
			existing = prose
		} else {
			existing = w.Description
		}
	}
	body := renderPRBody(feat, ref, existing, notes)

	res := CheckpointResult{Ref: ref.String()}
	if s.Provenance != nil {
		body = provenance.RenderBody(body, *s.Provenance, s.hooksState(ctx, w.Worktree))
	}
	if w.PRURL == "" {
		// Push the worker branch to origin BEFORE asking gh to open a PR.
		// gh pr create only fills in head/base SHAs by looking them up via
		// the GitHub API; if the branch isn't on origin yet, that lookup
		// returns empty and the call fails opaquely with
		//   "Head sha can't be blank, Base sha can't be blank,
		//    No commits between <base> and <head>"
		// which leaves the worker half-checkpointed (commit local-only,
		// registry still has no pr_url).
		//
		// --force-with-lease (mirroring the update path on line 100) is
		// safe because the `fetch origin` above refreshed origin/<branch>'s
		// ref. It covers three cases uniformly: branch absent on origin
		// (acts like a normal push), branch present and matches (no-op
		// fast-forward), branch present but diverged after a rebase (the
		// post-rebase HEAD wins without a non-fast-forward error stranding
		// the worker). --set-upstream wires up the tracking ref so the
		// follow-up update-path push has something to compare against.
		if out, err := s.Git.Run(ctx, "-C", w.Worktree, "push", leaseFlag(w.Branch, expect), "--set-upstream", "origin", w.Branch); err != nil {
			if moved := s.movedDuringPush(ctx, w, expect, err, out); moved != nil {
				return CheckpointResult{}, moved
			}
			return CheckpointResult{}, fmt.Errorf("checkpoint: push: %w: %s", err, strings.TrimSpace(string(out)))
		}
		pr, err := s.GH.PRCreate(ctx, gh.PRCreateOpts{Title: title, Body: body, Base: base, Head: w.Branch, Draft: true})
		if err != nil {
			return CheckpointResult{}, fmt.Errorf("checkpoint: pr create: %w", err)
		}
		res.Created = true
		res.PRURL = pr.URL
		res.PRState = "draft"
		// The stack block was rendered before this PR had a number, so its
		// own row read "(no PR yet)" until the next checkpoint. Re-render
		// with the number and edit once. Best-effort: the commits are pushed
		// and the PR exists, so a failed edit must not fail the checkpoint —
		// the next one re-renders the block anyway.
		numbered := feat
		numbered.Workers = append([]registry.Worker(nil), feat.Workers...)
		for i := range numbered.Workers {
			nw := &numbered.Workers[i]
			cand := identity.WorkerRef{Feature: feat.Name, User: nw.User, Purpose: nw.Purpose, Suffix: nw.Suffix}
			if cand.SameWorker(ref) {
				nw.PRURL = pr.URL
			}
		}
		_ = s.GH.PREdit(ctx, pr.Number, gh.PREditOpts{Body: renderPRBody(numbered, ref, body, notes)})
	} else {
		if out, err := s.Git.Run(ctx, "-C", w.Worktree, "push", leaseFlag(w.Branch, expect), "origin", w.Branch); err != nil {
			if moved := s.movedDuringPush(ctx, w, expect, err, out); moved != nil {
				return CheckpointResult{}, moved
			}
			return CheckpointResult{}, fmt.Errorf("checkpoint: force-push: %w: %s", err, strings.TrimSpace(string(out)))
		}
		if err := s.GH.PREdit(ctx, prNumber(w.PRURL), gh.PREditOpts{Base: base, Body: body}); err != nil {
			return CheckpointResult{}, fmt.Errorf("checkpoint: pr edit: %w", err)
		}
		res.PRURL = w.PRURL
		res.PRState = w.PRState
	}

	// Persist PR state.
	if err := s.Store.Update(func(r *registry.Registry) error {
		f, wIdx := findWorker(*r, ref)
		if f < 0 {
			return nil
		}
		r.Features[f].Workers[wIdx].PRURL = res.PRURL
		r.Features[f].Workers[wIdx].PRState = res.PRState
		return nil
	}); err != nil {
		return CheckpointResult{}, err
	}
	return res, nil
}

// findWorker returns the (featureIndex, workerIndex) of the worker matching
// ref, or (-1, -1).
//
// Matches on the RECONSTRUCTED leaf string (identity.WorkerRef.String()'s
// "purpose[-suffix]" tail), not on the split (Purpose, Suffix) fields
// component-wise (dotfiles#258). ParseWorkerRef's structural split is lossy:
// a purpose whose own trailing token happens to be a suffix-wordlist word
// (e.g. stored as Purpose="apt-pin", Suffix="") re-splits on the next parse
// as Purpose="apt", Suffix="pin". Component-wise comparison then misses,
// even though the joined leaf ("apt-pin") is identical on both sides —
// concatenation makes the split point irrelevant to the reconstructed
// string, so comparing the reconstruction is exact regardless of how either
// side happened to split.
func findWorker(reg registry.Registry, ref identity.WorkerRef) (int, int) {
	for fi := range reg.Features {
		f := reg.Features[fi]
		for wi := range f.Workers {
			w := f.Workers[wi]
			cand := identity.WorkerRef{Feature: f.Name, User: w.User, Purpose: w.Purpose, Suffix: w.Suffix}
			if cand.SameWorker(ref) {
				return fi, wi
			}
		}
	}
	return -1, -1
}

// renderPRBody builds the PR body from three layers: free-form prose, the
// feature-notes section, and the stack section. Only the latter two are
// managed; everything else is preserved verbatim.
//
// existing is the PR's current body, or "" when creating. Passing it is what
// makes human-authored descriptions durable: this used to rebuild the body
// from the worker's one-line registry Description on every checkpoint and
// PREdit it back, so any prose a reviewer or author wrote was silently
// destroyed on the next checkpoint. The stack renderer was always
// marker-scoped and idempotent — only this call site was discarding the text
// it was supposed to preserve.
func renderPRBody(f registry.Feature, here identity.WorkerRef, existing, notes string) string {
	view := stack.StackView{Feature: f.Name}
	desc := ""
	siblings := siblingLabels(f)
	users := make(map[string]bool, len(f.Workers))
	for _, w := range f.Workers {
		users[w.User] = true
	}
	for _, w := range f.Workers {
		cand := identity.WorkerRef{Feature: f.Name, User: w.User, Purpose: w.Purpose, Suffix: w.Suffix}
		isHere := cand.SameWorker(here)
		if isHere {
			desc = w.Description
		}
		view.Entries = append(view.Entries, stack.Entry{
			PRNumber: prNumber(w.PRURL),
			Ref:      cand.Leaf(),
			Base:     displayBase(w.BaseBranch, siblings, users),
			Here:     isHere,
		})
	}
	base := existing
	if strings.TrimSpace(base) == "" {
		base = desc
	}
	return stack.RenderBody(stack.RenderNotes(base, notes), view)
}

// siblingLabels maps each worker branch in the feature to how the stack block
// names it: the PR number when it has one, else the worker's leaf. Branch
// names carry the user segment (the git login slug), and PR bodies are
// public, so the block never prints a raw worker branch.
func siblingLabels(f registry.Feature) map[string]string {
	m := make(map[string]string, len(f.Workers))
	for _, w := range f.Workers {
		cand := identity.WorkerRef{Feature: f.Name, User: w.User, Purpose: w.Purpose, Suffix: w.Suffix}
		label := cand.Leaf()
		if n := prNumber(w.PRURL); n > 0 {
			label = fmt.Sprintf("#%d", n)
		}
		m[w.Branch] = label
	}
	return m
}

// displayBase is the base branch as the stack block shows it: a sibling
// worker's branch becomes its label, another feature's worker branch
// (feature/<f>/<user>/<leaf>, the leaf possibly holding more slashes) drops
// the user segment. Any other base (main, a release branch) is shown with
// every path segment that equals a worker's user removed.
func displayBase(base string, siblings map[string]string, users map[string]bool) string {
	if label, ok := siblings[base]; ok {
		return label
	}
	if parts := strings.Split(base, "/"); len(parts) >= 4 && parts[0] == "feature" {
		return parts[1] + "/" + strings.Join(parts[3:], "/")
	}
	parts := strings.Split(base, "/")
	kept := parts[:0]
	for _, p := range parts {
		if !users[p] {
			kept = append(kept, p)
		}
	}
	if len(kept) == 0 {
		return "(a user branch)"
	}
	return strings.Join(kept, "/")
}

// currentPRBody fetches a PR's body so renderPRBody can preserve it. A failed
// lookup yields "" and the caller falls back to the worker description —
// degrading to the old behaviour rather than failing a checkpoint whose
// commits are already pushed.
func (s *Service) currentPRBody(ctx context.Context, prURL string) string {
	if s.GH == nil || prURL == "" {
		return ""
	}
	pr, err := s.GH.PRView(ctx, prNumber(prURL))
	if err != nil {
		return ""
	}
	return pr.Body
}

// openPRForBranch returns the open PR whose head is branch, if one exists.
// It is best-effort: a gh error (auth, network, no such repo) is swallowed
// and reported as "not found", so checkpoint degrades to its prior create
// behaviour rather than failing on a transient list error. Used to adopt a
// PR that exists on GitHub but isn't recorded in the registry row yet.
func openPRForBranch(ctx context.Context, c gh.Client, branch string) (gh.PR, bool) {
	if branch == "" {
		return gh.PR{}, false
	}
	prs, err := c.PRList(ctx, gh.PRFilter{State: "open", Head: branch, Limit: 1})
	if err != nil || len(prs) == 0 {
		return gh.PR{}, false
	}
	return prs[0], true
}

var prURLNumRe = regexp.MustCompile(`/pull/(\d+)`)

func prNumber(url string) int {
	m := prURLNumRe.FindStringSubmatch(url)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// hooksState describes, for the PR's provenance section, whether the global
// privacy git hooks run in the worktree.
func (s *Service) hooksState(ctx context.Context, worktree string) string {
	res, err := hookguard.Inspect(ctx, s.Git, worktree)
	switch {
	case err != nil:
		return "unknown (" + err.Error() + ")"
	case res.Kind != hookguard.OK:
		return fmt.Sprintf("off: a repo-local core.hooksPath (%s) replaces the global hooks", res.Kind)
	case res.Global == "":
		return "none: no global core.hooksPath, so the privacy hooks are not installed"
	default:
		return "global (core.hooksPath not overridden in this worktree)"
	}
}
