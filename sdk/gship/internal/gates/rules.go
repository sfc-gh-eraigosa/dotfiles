package gates

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/gh"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/glob"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

// rules evaluates the human-approval rule, CODEOWNERS, protected branches
// and every merge.require entry, each with pass/fail and its evidence.
func (r *run) rules(ctx context.Context) Result {
	v, err := r.pull(ctx)
	if err != nil {
		return fail("rules", err.Error())
	}
	c := r.a.Cfg
	res := Result{Gate: "rules", Status: Pass, Lines: []string{fmt.Sprintf("profile %s; merge.who %s; via %s", c.Profile, c.Merge.Who, c.Merge.Via)}}
	add := func(ok bool, name, ev string) {
		tag := "ok  "
		if !ok {
			tag = "FAIL"
			res.Status = Fail
		}
		res.Lines = append(res.Lines, fmt.Sprintf("%s %s: %s", tag, name, ev))
	}

	need := c.Review.Human.Required
	for _, q := range c.Merge.Require {
		if q.Rule == "approvals" && q.N > need {
			need = q.N // the stricter of the two rules holds
		}
	}
	got, who, err := r.approvals(ctx, v)
	if err != nil {
		add(false, "human approvals", err.Error())
	} else {
		add(got >= need, "human approvals", fmt.Sprintf("%d of %d required (%s)", got, need, firstOf(strings.Join(who, ", "), "none")))
	}
	if c.Review.Human.Codeowners {
		add(v.ReviewDecision == "APPROVED", "codeowners", "reviewDecision "+firstOf(v.ReviewDecision, "(none: branch protection does not require a CODEOWNERS review)"))
	}
	if slices.Contains(c.Merge.ProtectBranches, v.HeadRefName) {
		add(false, "protect_branches", "head branch "+v.HeadRefName+" is protected and is never merged from")
	} else if len(c.Merge.ProtectBranches) > 0 {
		add(true, "protect_branches", "head "+v.HeadRefName+" is not protected")
	}
	for _, q := range c.Merge.Require {
		switch q.Rule {
		case "checks":
			req, known := r.a.GH.RequiredChecks(ctx, r.pr)
			ok, lines := CIVerdict(v.StatusCheckRollup, req, known)
			add(ok, "checks", strings.Join(lines, "; "))
		case "up_to_date":
			s := v.MergeStateStatus
			if v.State == "MERGED" {
				add(true, "up_to_date", "n/a: the PR is merged")
				break
			}
			add(s != "BEHIND" && s != "DIRTY" && s != "UNKNOWN" && s != "", "up_to_date", "mergeStateStatus "+firstOf(s, "(empty)"))
		case "no_unresolved_threads":
			ts, err := r.a.GH.Threads(ctx, r.pr)
			if err != nil {
				add(false, "no_unresolved_threads", err.Error())
				break
			}
			var open []string
			for _, t := range ts {
				if !t.IsResolved {
					open = append(open, fmt.Sprintf("%s (%s)", t.Path, t.Author))
				}
			}
			add(len(open) == 0, "no_unresolved_threads", strings.TrimSpace(fmt.Sprintf("%d of %d threads unresolved %s", len(open), len(ts), strings.Join(open, ", "))))
		case "no_changes_requested":
			var by []string
			for _, rv := range v.LatestReviews {
				if rv.State == "CHANGES_REQUESTED" {
					by = append(by, rv.Author.Login)
				}
			}
			add(len(by) == 0, "no_changes_requested", strings.TrimSpace(fmt.Sprintf("%d reviewers requesting changes %s", len(by), strings.Join(by, ", "))))
		case "labels":
			for _, l := range q.Labels {
				add(v.HasLabel(l), "label "+l, presence(v.HasLabel(l)))
			}
		case "no_labels":
			for _, l := range q.Labels {
				add(!v.HasLabel(l), "no label "+l, presence(v.HasLabel(l)))
			}
		case "no_p0_alert":
			ok, ev := r.noP0(ctx, v, q)
			add(ok, "no_p0_alert", ev)
		case "approvals":
			// counted above with the human-approval rule
		}
	}
	return res
}

func presence(b bool) string {
	if b {
		return "present"
	}
	return "absent"
}

// noP0 reads the alert-gate check from the rollup; with no such check it
// runs the rule's command when one is given.
func (r *run) noP0(ctx context.Context, v *gh.PR, q shipit.Require) (bool, string) {
	for _, c := range Newest(v.StatusCheckRollup) {
		if c.Label() == "alert-gate" {
			return c.Outcome() == "pass", "alert-gate check " + c.Outcome()
		}
	}
	if q.Run == "" {
		return false, "no alert-gate check on this PR and no command given"
	}
	cmd := runner.Shell(shipit.FillShell(q.Run, map[string]string{"PR": fmt.Sprint(r.pr), "N": fmt.Sprint(r.pr)}))
	cmd.Dir = r.a.Root
	out, err := r.a.R.Run(ctx, cmd)
	if err != nil {
		return false, err.Error()
	}
	return out.Exit == 0, fmt.Sprintf("%s: exit %d", cmd.String(), out.Exit)
}

// approvals counts distinct human approvals that the rule accepts.
func (r *run) approvals(ctx context.Context, v *gh.PR) (int, []string, error) {
	h := r.a.Cfg.Review.Human
	allowed := map[string]bool{}
	for _, ap := range h.Approvers {
		if org, team, ok := strings.Cut(ap, "/"); ok {
			ms, err := r.a.GH.TeamMembers(ctx, org, team)
			if err != nil {
				return 0, nil, err
			}
			for _, m := range ms {
				allowed[strings.ToLower(m)] = true
			}
		} else {
			allowed[strings.ToLower(ap)] = true
		}
	}
	seen := map[string]bool{}
	var who []string
	for _, rv := range v.LatestReviews {
		l := strings.ToLower(rv.Author.Login)
		if rv.State != "APPROVED" || l == "" || seen[l] || strings.HasSuffix(l, "[bot]") {
			continue
		}
		if l == strings.ToLower(v.Author.Login) && !h.SelfApprove {
			continue
		}
		if len(h.Approvers) > 0 && !allowed[l] {
			continue
		}
		seen[l] = true
		who = append(who, rv.Author.Login)
	}
	return len(who), who, nil
}

// shipped confirms each ship rule that got a changed path.
func (r *run) shipped(ctx context.Context) Result {
	v, err := r.pull(ctx)
	if err != nil {
		return fail("shipped", err.Error())
	}
	if v.State != "MERGED" {
		return fail("shipped", "PR is "+v.State+"; shipping starts after the merge")
	}
	files, err := r.changed(ctx)
	if err != nil {
		return fail("shipped", err.Error())
	}
	c := r.a.Cfg
	res := Result{Gate: "shipped", Status: Pass, Lines: []string{fmt.Sprintf("merge commit %s; ship.when %s", v.MergeOid(), c.Ship.When)}}
	byRule := map[int][]string{}
	var orphan []string
	for _, f := range files {
		hit := -1
		for i, rule := range c.Ship.Rules {
			if glob.Any(rule.Paths, f) {
				hit = i
				break
			}
		}
		if hit < 0 {
			orphan = append(orphan, f)
		} else {
			byRule[hit] = append(byRule[hit], f)
		}
	}
	if len(orphan) > 0 {
		res.Status = Fail
		res.Lines = append(res.Lines, fmt.Sprintf("FAIL no ship rule for %d paths (e.g. %s): the config needs one", len(orphan), orphan[0]))
	}
	vars := map[string]string{"merge": v.MergeOid(), "head": v.HeadRefOid, "PR": fmt.Sprint(r.pr), "N": fmt.Sprint(r.pr), "repo": r.a.GH.Repo}
	for i, rule := range c.Ship.Rules {
		fs, ok := byRule[i]
		if !ok {
			continue
		}
		done := firstOf(rule.Shipped, c.Ship.Shipped)
		label := fmt.Sprintf("rule %d %v (%d paths)", i, rule.Paths, len(fs))
		switch {
		case rule.Check != nil && rule.Check.Run != "":
			cmd := runner.Shell(shipit.FillShell(rule.Check.Run, vars))
			cmd.Dir = r.a.Root
			out, err := r.a.R.Run(ctx, cmd)
			res.Evidence = append(res.Evidence, runner.Summarize(cmd, out, 3))
			want := shipit.Fill(rule.Check.Contains, vars)
			emptied := rule.Check.Contains != "" && strings.TrimSpace(want) == ""
			okay := err == nil && !emptied && out.Exit == 0 && (want == "" || strings.Contains(out.Stdout, want))
			if !okay {
				res.Status = Fail
				res.Lines = append(res.Lines, fmt.Sprintf("FAIL %s: check exit %d%s%s; done means: %s", label, out.Exit, containsNote(want, out.Stdout), errNote(err), done))
			} else {
				res.Lines = append(res.Lines, strings.TrimSuffix(fmt.Sprintf("ok   %s: check passed; %s", label, done), "; "))
			}
		case rule.Command == "" && rule.Skill == "":
			res.Lines = append(res.Lines, fmt.Sprintf("ok   %s: merged; the rule names no ship action (%s)", label, firstOf(done, rule.Note)))
		default:
			res.Status = Fail
			act := rule.Skill
			if act == "" {
				act = rule.Command
			}
			res.Lines = append(res.Lines, fmt.Sprintf("FAIL %s: ships by %q but has no check; add ship.rules[%d].check {run, contains} so gate 4 can confirm: %s", label, act, i, done))
		}
	}
	return res
}

func containsNote(want, out string) string {
	if want == "" || strings.Contains(out, want) {
		return ""
	}
	return fmt.Sprintf(", output lacks %q", want)
}
