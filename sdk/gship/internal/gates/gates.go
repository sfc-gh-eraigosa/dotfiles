// Package gates runs the land gates in order: reviews, ci, evidence, the
// config's extra gates, the merge rules, shipped, soak. Each gate keeps the
// commands it ran and a summary of their output as evidence. The first
// failing gate stops the run unless KeepGoing is set.
package gates

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/app"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/gh"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/glob"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/review"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/soak"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/state"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

// Statuses.
const (
	Pass   = "pass"
	Fail   = "fail"
	NotRun = "not-run"
)

// PreMerge are the gates that must pass before a merge.
var PreMerge = []string{"reviews", "ci", "evidence", "extra", "rules"}

// Order is every gate, in order. "extra" stands for the config's extra gates.
var Order = []string{"reviews", "ci", "evidence", "extra", "rules", "shipped", "soak"}

// Result is one gate's outcome.
type Result struct {
	Gate     string           `json:"gate"`
	Status   string           `json:"status"`
	Lines    []string         `json:"lines"`
	Evidence []runner.Summary `json:"evidence"`
}

// Report is a gates run.
type Report struct {
	PR        int      `json:"pr"`
	Repo      string   `json:"repo"`
	URL       string   `json:"url,omitempty"`
	State     string   `json:"state,omitempty"`
	OK        bool     `json:"ok"`
	Results   []Result `json:"results"`
	BodyLines []string `json:"body_lines,omitempty"`
}

// Options select and shape a run.
type Options struct {
	Only      []string
	Author    string
	KeepGoing bool
}

// Fields is what gates read from gh pr view.
var Fields = []string{"number", "url", "state", "isDraft", "headRefOid", "headRefName", "baseRefName", "mergeStateStatus",
	"reviewDecision", "author", "mergeCommit", "labels", "latestReviews", "reviewRequests", "statusCheckRollup"}

type run struct {
	a     *app.App
	pr    int
	o     Options
	view  *gh.PR
	files []string
}

// Run evaluates the selected gates.
func Run(ctx context.Context, a *app.App, pr int, o Options) (*Report, error) {
	sel := o.Only
	if len(sel) == 0 {
		sel = Order
	}
	for _, s := range sel {
		if !slices.Contains(Order, s) {
			return nil, fmt.Errorf("unknown gate %q (one of %s)", s, strings.Join(Order, ", "))
		}
	}
	repo, err := a.GH.RepoName(ctx)
	if err != nil {
		return nil, err
	}
	r := &run{a: a, pr: pr, o: o}
	rep := &Report{PR: pr, Repo: repo, OK: true}
	stopped := false
	for _, name := range Order {
		if !slices.Contains(sel, name) {
			continue
		}
		if name == "extra" && len(extras(a.Cfg)) == 0 {
			continue
		}
		if stopped {
			rep.Results = append(rep.Results, Result{Gate: name, Status: NotRun, Lines: []string{"not run: an earlier gate failed"}})
			continue
		}
		res := r.gate(ctx, name, rep)
		res.Evidence = append(a.GH.TakeLog(), res.Evidence...)
		rep.Results = append(rep.Results, res)
		if res.Status != Pass {
			rep.OK = false
			stopped = !o.KeepGoing
		}
	}
	if r.view != nil {
		rep.URL, rep.State = r.view.URL, r.view.State
	}
	return rep, nil
}

func extras(c *shipit.Config) []shipit.Gate {
	var out []shipit.Gate
	for _, g := range c.Gates {
		if !slices.Contains(shipit.FiveGates, g.Name) && g.Run != "" {
			out = append(out, g)
		}
	}
	return out
}

func (r *run) pull(ctx context.Context) (*gh.PR, error) {
	if r.view == nil {
		v, err := r.a.GH.View(ctx, r.pr, Fields...)
		if err != nil {
			return nil, err
		}
		r.view = &v
	}
	return r.view, nil
}

func (r *run) changed(ctx context.Context) ([]string, error) {
	if r.files == nil {
		f, err := r.a.GH.Files(ctx, r.pr)
		if err != nil {
			return nil, err
		}
		r.files = f
	}
	return r.files, nil
}

func fail(gate string, lines ...string) Result { return Result{Gate: gate, Status: Fail, Lines: lines} }

func (r *run) gate(ctx context.Context, name string, rep *Report) Result {
	switch name {
	case "reviews":
		return r.reviews(ctx, rep)
	case "ci":
		return r.ci(ctx)
	case "evidence":
		return r.evidence(ctx)
	case "extra":
		return r.extra(ctx)
	case "rules":
		return r.rules(ctx)
	case "shipped":
		return r.shipped(ctx)
	case "soak":
		return r.soak(ctx)
	}
	return fail(name, "unknown gate")
}

func (r *run) reviews(ctx context.Context, rep *Report) Result {
	dir, err := r.a.StateDir(ctx, r.pr)
	if err != nil {
		return fail("reviews", "cannot find the PR's evidence folder: "+err.Error())
	}
	native, err1 := review.Load(dir, review.Native)
	second, err2 := review.Load(dir, review.Second)
	if err1 != nil || err2 != nil {
		return fail("reviews", fmt.Sprintf("unreadable review record: %v %v", err1, err2))
	}
	v, err := r.pull(ctx)
	if err != nil {
		return fail("reviews", "cannot read the PR head the reviews must cover: "+err.Error())
	}
	g := review.Gate(r.a.Cfg, native, second, r.o.Author, v.HeadRefOid)
	for _, l := range g.Lines {
		rep.BodyLines = append(rep.BodyLines, strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(l, "ok"), "FAIL")))
	}
	res := Result{Gate: "reviews", Status: Pass, Lines: append([]string{"records: " + dir}, g.Lines...)}
	if !g.OK {
		res.Status = Fail
	}
	return res
}

// Newest returns the newest run of each check, sorted by name.
func Newest(checks []gh.Check) []gh.Check {
	by := map[string]gh.Check{}
	for _, c := range checks {
		if old, ok := by[c.Label()]; !ok || !c.When().Before(old.When()) {
			by[c.Label()] = c
		}
	}
	out := make([]gh.Check, 0, len(by))
	for _, c := range by {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label() < out[j].Label() })
	return out
}

func (r *run) ci(ctx context.Context) Result {
	v, err := r.pull(ctx)
	if err != nil {
		return fail("ci", err.Error())
	}
	req, known := r.a.GH.RequiredChecks(ctx, r.pr)
	ok, lines := CIVerdict(v.StatusCheckRollup, req, known)
	res := Result{Gate: "ci", Status: Pass, Lines: lines}
	if !ok {
		res.Status = Fail
	}
	return res
}

// CIVerdict passes when every required check passed. With the required
// list known (gh pr checks --required), a red or pending check outside it is
// named and passed over; without it, every newest check counts.
func CIVerdict(rollup []gh.Check, required []gh.Required, known bool) (bool, []string) {
	if known && len(required) == 0 {
		known = false // an empty required list judges nothing: every check counts
	}
	checks := Newest(rollup)
	if len(checks) == 0 && !known {
		return false, []string{"no checks reported yet"}
	}
	req := map[string]string{}
	for _, q := range required {
		req[q.Name] = q.Bucket
	}
	var bad, passedOver []string
	pass, counted := 0, 0
	for _, c := range checks {
		_, isReq := req[c.Label()]
		if known && !isReq {
			if o := c.Outcome(); o != "pass" {
				passedOver = append(passedOver, fmt.Sprintf("not required, passed over: %s %s (%s) %s", o, c.Label(), strings.ToLower(firstOf(c.Conclusion, firstOf(c.Status, c.State))), firstOf(c.DetailsURL, c.TargetURL)))
			}
			continue
		}
		if known {
			continue // judged from the required list below
		}
		counted++
		switch c.Outcome() {
		case "pass":
			pass++
		case "pending":
			bad = append(bad, fmt.Sprintf("pending %s (%s)", c.Label(), strings.ToLower(firstOf(c.Status, c.State))))
		default:
			bad = append(bad, fmt.Sprintf("red     %s (%s) %s", c.Label(), strings.ToLower(firstOf(c.Conclusion, c.State)), firstOf(c.DetailsURL, c.TargetURL)))
		}
	}
	var lines []string
	if known {
		for _, q := range required {
			counted++
			switch q.Bucket {
			case "pass", "skipping":
				pass++
			case "pending":
				bad = append(bad, "pending "+q.Name+" (required)")
			default:
				bad = append(bad, fmt.Sprintf("red     %s (required, %s)", q.Name, q.Bucket))
			}
		}
		lines = append(lines, fmt.Sprintf("%d/%d required checks green (gh pr checks --required)", pass, counted))
	} else {
		lines = append(lines, fmt.Sprintf("%d/%d checks green (newest run per check; no required list, so every check counts)", pass, counted))
	}
	lines = append(lines, bad...)
	return len(bad) == 0, append(lines, passedOver...)
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (r *run) evidence(ctx context.Context) Result {
	files, err := r.changed(ctx)
	if err != nil {
		return fail("evidence", err.Error())
	}
	c := r.a.Cfg
	if !c.Demo.Required {
		return Result{Gate: "evidence", Status: Pass, Lines: []string{"demo.required is false"}}
	}
	exempt := len(files) > 0
	for _, f := range files {
		if !glob.Any(c.Demo.Exempt, f) {
			exempt = false
			break
		}
	}
	if exempt {
		return Result{Gate: "evidence", Status: Pass, Lines: []string{fmt.Sprintf("all %d changed files match demo.exempt", len(files))}}
	}
	tmpl := c.EvidenceTemplate()
	if r.a.Evidence != "" {
		tmpl = r.a.Evidence
	}
	got := state.Matches(tmpl, files)
	if len(got) == 0 {
		return fail("evidence", fmt.Sprintf("no changed file under %s (%d files changed)", tmpl, len(files)))
	}
	lines := []string{fmt.Sprintf("%d evidence files under %s", len(got), tmpl)}
	for i, f := range got {
		if i == 5 {
			lines = append(lines, fmt.Sprintf("… and %d more", len(got)-5))
			break
		}
		lines = append(lines, "  "+f)
	}
	return Result{Gate: "evidence", Status: Pass, Lines: lines}
}

func (r *run) extra(ctx context.Context) Result {
	res := Result{Gate: "extra", Status: Pass}
	for _, g := range extras(r.a.Cfg) {
		cmd := runner.Shell(shipit.FillShell(g.Run, map[string]string{"PR": fmt.Sprint(r.pr), "N": fmt.Sprint(r.pr)}))
		cmd.Dir = r.a.Root
		out, err := r.a.R.Run(ctx, cmd)
		res.Evidence = append(res.Evidence, runner.Summarize(cmd, out, 3))
		if err != nil || out.Exit != 0 {
			res.Status = Fail
			res.Lines = append(res.Lines, fmt.Sprintf("FAIL %s (exit %d)%s", g.Name, out.Exit, errNote(err)))
		} else {
			res.Lines = append(res.Lines, "ok   "+g.Name)
		}
	}
	return res
}

func (r *run) soak(ctx context.Context) Result {
	dir, err := r.a.StateDir(ctx, r.pr)
	if err != nil {
		return fail("soak", "cannot find the PR's evidence folder: "+err.Error())
	}
	s, err := soak.Load(dir)
	if err != nil {
		return fail("soak", err.Error())
	}
	if s == nil {
		return fail("soak", fmt.Sprintf("no soak started (gship soak start %d)", r.pr))
	}
	sc := soak.Status(s, r.a.Now())
	res := Result{Gate: "soak", Status: Fail, Lines: []string{fmt.Sprintf("%s: %d/%d re-checks", sc.Message, sc.TicksDone, sc.TicksWanted)}}
	if s.Status == "complete" {
		res.Status = Pass
	}
	return res
}

// errNote names a runner error (the command never ran, or timed out) so a
// failure line does not read as a plain non-zero exit.
func errNote(err error) string {
	if err == nil {
		return ""
	}
	return ": " + err.Error()
}
