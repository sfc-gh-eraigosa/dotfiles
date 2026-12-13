package gates_test

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/gates"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/gh"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/merge"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/review"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/soak"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/state"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/testkit"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

var update = flag.Bool("update", false, "rewrite golden files")

const cfgTeam = `profile: team
demo:
  path: "demos/<date>-<slug>/README.md"
  exempt: ["docs/**"]
validate:
  evidence: "demos/<date>-<slug>/evidence/"
ship:
  rules:
    - paths: ["web/**"]
      skill: images-ship
      check: {run: "curl -s https://web/version", contains: "<merge>"}
    - paths: ["docs/**", "demos/**"]
      shipped: "merged (nothing is served)"
gates: [reviews, ci, evidence, {name: changelog, run: "test -f CHANGELOG.md"}, shipped, soak]
verify:
  run:
    - {name: ready, run: "curl -fsS https://web/readyz"}
`

func check(name, conclusion string, at time.Time) gh.Check {
	return gh.Check{Typename: "CheckRun", Name: name, Status: "COMPLETED", Conclusion: conclusion, StartedAt: gh.Time{Time: at}, CompletedAt: gh.Time{Time: at.Add(time.Minute)}}
}

func basePR(state string) gh.PR {
	t := testkit.T0
	p := gh.PR{Number: 7, URL: "https://github.com/acme/widget/pull/7", State: state, HeadRefOid: "head123456789", HeadRefName: "feature/x",
		BaseRefName: "main", MergeStateStatus: "CLEAN", ReviewDecision: "APPROVED", Author: gh.Login{Login: "author1"},
		StatusCheckRollup: []gh.Check{
			check("test", "FAILURE", t), check("test", "SUCCESS", t.Add(time.Hour)), // re-run: newest wins
			check("lint", "SUCCESS", t), {Typename: "StatusContext", Context: "alert-gate", State: "SUCCESS", StartedAt: gh.Time{Time: t}},
		},
		LatestReviews: []gh.Review{{Author: gh.Login{Login: "rev1"}, State: "APPROVED"}, {Author: gh.Login{Login: "author1"}, State: "APPROVED"}, {Author: gh.Login{Login: "ci[bot]"}, State: "APPROVED"}},
	}
	if state == "MERGED" {
		p.MergeCommit = &struct{ Oid string }{Oid: "merge7777777"}
	}
	return p
}

func setup(t *testing.T, cfg string, pr gh.PR) (*testkit.Kit, string) {
	k := testkit.New(t, cfg)
	k.PRFiles(7, "web/app.ts", "demos/2026-12-12-x/README.md", "demos/2026-12-12-x/evidence/run.txt")
	k.PRView(7, gates.Fields, pr)
	k.Threads(7, true, true)
	k.On("test -f CHANGELOG.md", "", 0)
	k.On("curl -s https://web/version", "revision merge7777777\n", 0)
	k.On("curl -fsS https://web/readyz", "ok\n", 0)
	k.On(testkit.GH("pr", "checks", "7", "--repo", testkit.Repo, "--required", "--json", "name,bucket"), `[{"name":"test","bucket":"pass"},{"name":"lint","bucket":"pass"}]`, 0)
	dir, err := k.A.StateDir(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	return k, dir
}

func writeReviews(t *testing.T, k *testkit.Kit, dir string) {
	for _, r := range []*review.Record{
		{PR: 7, Stage: review.Native, Status: review.Done, Provider: "native", Family: "anthropic", Model: "opus", Effort: "high", Concerns: []review.Concern{}, SHA: "head123456789"},
		{PR: 7, Stage: review.Second, Status: review.Triaged, Provider: "agy", Family: "google", Concerns: []review.Concern{{Text: "x"}}, Fixed: 1, SHA: "old0000", TriagedSHA: "head123456789"},
	} {
		if err := review.Save(dir, r, k.A.Cfg); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAllGatesPassGolden(t *testing.T) {
	k, dir := setup(t, cfgTeam, basePR("MERGED"))
	writeReviews(t, k, dir)
	if _, err := soak.Start(context.Background(), k.A, 7, dir); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		k.Clock.Advance(10 * time.Minute)
		if _, _, err := soak.Do(context.Background(), k.A, 7, dir); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := gates.Run(context.Background(), k.A, 7, gates.Options{})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.MarshalIndent(rep, "", "  ")
	got = []byte(strings.ReplaceAll(string(got), k.Root, "<root>"))
	golden := filepath.Join("testdata", "gates_pass.golden.json")
	if *update {
		_ = os.MkdirAll("testdata", 0o750)
		_ = os.WriteFile(golden, append(got, '\n'), 0o600)
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(want)) != strings.TrimSpace(string(got)) {
		t.Fatalf("golden mismatch (go test ./internal/gates -update):\n%s", got)
	}
	if !rep.OK {
		t.Fatal("want all pass")
	}
}

func TestGateFailures(t *testing.T) {
	cases := []struct {
		name  string
		cfg   string
		pr    func(p *gh.PR)
		prep  func(k *testkit.Kit, dir string)
		only  string
		fails string
		line  string
	}{
		{"ci red", cfgTeam, func(p *gh.PR) {
			p.StatusCheckRollup = append(p.StatusCheckRollup, check("lint", "FAILURE", testkit.T0.Add(2*time.Hour)))
		}, func(k *testkit.Kit, _ string) {
			k.On(testkit.GH("pr", "checks", "7", "--repo", testkit.Repo, "--required", "--json", "name,bucket"), "", 1)
		}, "ci", "ci", "red     lint (failure)"},
		{"ci pending", cfgTeam, func(p *gh.PR) {
			p.StatusCheckRollup = append(p.StatusCheckRollup, gh.Check{Typename: "CheckRun", Name: "e2e", Status: "IN_PROGRESS", StartedAt: gh.Time{Time: testkit.T0}})
		}, func(k *testkit.Kit, _ string) {
			k.On(testkit.GH("pr", "checks", "7", "--repo", testkit.Repo, "--required", "--json", "name,bucket"), "", 1)
		}, "ci", "ci", "pending e2e"},
		{"not required passed over", cfgTeam, func(p *gh.PR) {
			p.StatusCheckRollup = append(p.StatusCheckRollup, check("docs", "FAILURE", testkit.T0))
		}, nil, "ci", "", "not required, passed over: fail docs (failure)"},
		{"required red", cfgTeam, nil, func(k *testkit.Kit, _ string) {
			k.On(testkit.GH("pr", "checks", "7", "--repo", testkit.Repo, "--required", "--json", "name,bucket"), `[{"name":"test","bucket":"fail"}]`, 0)
		}, "ci", "ci", "red     test (required, fail)"},
		{"no required list", cfgTeam, nil, func(k *testkit.Kit, _ string) {
			k.On(testkit.GH("pr", "checks", "7", "--repo", testkit.Repo, "--required", "--json", "name,bucket"), "", 1)
		}, "ci", "", "no required list, so every check counts"},
		{"ci none", cfgTeam, func(p *gh.PR) { p.StatusCheckRollup = nil }, func(k *testkit.Kit, _ string) {
			k.On(testkit.GH("pr", "checks", "7", "--repo", testkit.Repo, "--required", "--json", "name,bucket"), "", 1)
		}, "ci", "ci", "no checks reported yet"},
		{"status context red", cfgTeam, func(p *gh.PR) {
			p.StatusCheckRollup = []gh.Check{{Typename: "StatusContext", Context: "deploy", State: "ERROR"}}
		}, func(k *testkit.Kit, _ string) {
			k.On(testkit.GH("pr", "checks", "7", "--repo", testkit.Repo, "--required", "--json", "name,bucket"), "", 1)
		}, "ci", "ci", "red     deploy (error)"},
		{"no reviews", cfgTeam, nil, nil, "reviews", "reviews", "no native review recorded"},
		{"approvals short", cfgTeam + "review:\n  human:\n    required: 2\n", nil, nil, "rules", "rules", "FAIL human approvals: 1 of 2 required (rev1)"},
		{"self approve allowed", cfgTeam + "review:\n  human:\n    required: 2\n    self_approve: true\n", nil, nil, "rules", "", "ok   human approvals: 2 of 2 required (rev1, author1)"},
		{"approvers filter", cfgTeam + "review:\n  human:\n    approvers: [someone]\n", nil, nil, "rules", "rules", "0 of 1 required (none)"},
		{"codeowners", cfgTeam, func(p *gh.PR) { p.ReviewDecision = "REVIEW_REQUIRED" }, nil, "rules", "rules", "FAIL codeowners: reviewDecision REVIEW_REQUIRED"},
		{"behind", cfgTeam, func(p *gh.PR) { p.State, p.MergeStateStatus = "OPEN", "BEHIND" }, nil, "rules", "rules", "FAIL up_to_date: mergeStateStatus BEHIND"},
		{"threads", cfgTeam, nil, func(k *testkit.Kit, _ string) { k.Threads(7, true, false) }, "rules", "rules", "FAIL no_unresolved_threads: 1 of 2 threads unresolved f1.go (rev)"},
		{"changes requested", cfgTeam, func(p *gh.PR) {
			p.LatestReviews = append(p.LatestReviews, gh.Review{Author: gh.Login{Login: "rev2"}, State: "CHANGES_REQUESTED"})
		}, nil, "rules", "rules", "FAIL no_changes_requested: 1 reviewers requesting changes rev2"},
		{"labels", cfgTeam + "merge:\n  require: [{labels: [ready]}, {no_labels: [wip]}]\n", func(p *gh.PR) { p.Labels = []struct{ Name string }{{Name: "wip"}} }, nil, "rules", "rules", "FAIL label ready: absent"},
		{"p0 alert", cfgTeam + "merge:\n  require: [no_p0_alert]\n", func(p *gh.PR) {
			p.StatusCheckRollup = append(p.StatusCheckRollup, gh.Check{Typename: "StatusContext", Context: "alert-gate", State: "FAILURE", StartedAt: gh.Time{Time: testkit.T0.Add(3 * time.Hour)}})
		}, nil, "rules", "rules", "FAIL no_p0_alert: alert-gate check fail"},
		{"p0 by command", cfgTeam + "merge:\n  require: [{no_p0_alert: \"alerts-clear\"}]\n", func(p *gh.PR) { p.StatusCheckRollup = p.StatusCheckRollup[:3] }, func(k *testkit.Kit, _ string) { k.On("alerts-clear", "", 1) }, "rules", "rules", "FAIL no_p0_alert: alerts-clear: exit 1"},
		{"protected head", cfgTeam + "merge:\n  protect_branches: [feature/x]\n", nil, nil, "rules", "rules", "FAIL protect_branches"},
		{"extra gate", cfgTeam, nil, func(k *testkit.Kit, _ string) { k.On("test -f CHANGELOG.md", "", 1) }, "extra", "extra", "FAIL changelog (exit 1)"},
		{"not merged", cfgTeam, func(p *gh.PR) { p.State = "OPEN"; p.MergeCommit = nil }, nil, "shipped", "shipped", "PR is OPEN"},
		{"artifact stale", cfgTeam, nil, func(k *testkit.Kit, _ string) { k.On("curl -s https://web/version", "revision old\n", 0) }, "shipped", "shipped", `output lacks "merge7777777"`},
		{"no check", strings.Replace(cfgTeam, "      check: {run: \"curl -s https://web/version\", contains: \"<merge>\"}\n", "", 1), nil, nil, "shipped", "shipped", "has no check"},
		{"orphan path", strings.Replace(cfgTeam, `["docs/**", "demos/**"]`, `["docs/**"]`, 1), nil, nil, "shipped", "shipped", "no ship rule for 2 paths"},
		{"no soak", cfgTeam, nil, nil, "soak", "soak", "no soak started"},
		{"no evidence", cfgTeam, nil, func(k *testkit.Kit, _ string) {
			k.A.GH = &gh.Client{R: k.F, Repo: testkit.Repo}
			k.PRFiles(7, "web/app.ts")
		}, "evidence", "evidence", "no changed file under"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := basePR("MERGED")
			if c.pr != nil {
				c.pr(&p)
			}
			k, dir := setup(t, c.cfg, p)
			if c.prep != nil {
				c.prep(k, dir)
			}
			rep, err := gates.Run(context.Background(), k.A, 7, gates.Options{Only: []string{c.only}})
			if err != nil {
				t.Fatal(err)
			}
			var all []string
			failed := ""
			for _, r := range rep.Results {
				all = append(all, r.Lines...)
				if r.Status == gates.Fail && failed == "" {
					failed = r.Gate
				}
			}
			if failed != c.fails {
				t.Fatalf("failed gate %q want %q: %s", failed, c.fails, strings.Join(all, "\n"))
			}
			if !strings.Contains(strings.Join(all, "\n"), c.line) {
				t.Fatalf("want line %q in:\n%s", c.line, strings.Join(all, "\n"))
			}
		})
	}
}

func TestStopAndKeepGoing(t *testing.T) {
	k, _ := setup(t, cfgTeam, basePR("MERGED"))
	rep, err := gates.Run(context.Background(), k.A, 7, gates.Options{})
	if err != nil || rep.OK {
		t.Fatal(err)
	}
	if rep.Results[0].Status != gates.Fail || rep.Results[1].Status != gates.NotRun {
		t.Fatalf("%+v", rep.Results)
	}
	rep, _ = gates.Run(context.Background(), k.A, 7, gates.Options{KeepGoing: true})
	if rep.Results[1].Status != gates.Pass {
		t.Fatalf("%+v", rep.Results[1])
	}
	if _, err := gates.Run(context.Background(), k.A, 7, gates.Options{Only: []string{"vibes"}}); err == nil {
		t.Fatal("unknown gate")
	}
	evs := 0
	for _, r := range rep.Results {
		evs += len(r.Evidence)
	}
	if evs == 0 {
		t.Fatal("gates must carry their commands as evidence")
	}
}

func TestMerge(t *testing.T) {
	open := basePR("OPEN")
	open.MergeCommit = nil
	cases := []struct {
		name    string
		cfg     string
		env     map[string]string
		tty     bool
		byUser  string
		user    string
		perm    string
		dry     bool
		want    string
		errKind error
		ran     string
	}{
		{"agent without word", "", map[string]string{"CLAUDECODE": "1"}, false, "", "author1", "", false, "refused", merge.ErrRefused, ""},
		{"agent with word, author", "", map[string]string{"CLAUDECODE": "1"}, false, "merge it and ship it", "author1", "", false, "queued", nil, "gss feature pr --ready --merge"},
		{"person at terminal", "", nil, true, "", "author1", "", false, "queued", nil, "gss feature pr --ready --merge"},
		{"script without tty", "", nil, false, "", "author1", "", false, "refused", merge.ErrRefused, ""},
		{"not the author", "", nil, true, "", "someone", "", false, "refused", merge.ErrRefused, ""},
		{"human-only refuses agents", "merge:\n  who: human-only\n", map[string]string{"GEMINI_CLI": "1"}, false, "yes", "author1", "", false, "refused", merge.ErrRefused, ""},
		{"human-only at terminal", "merge:\n  who: human-only\n", nil, true, "", "", "", false, "queued", nil, "gss feature pr --ready --merge"},
		{"maintainer ok", "merge:\n  who: any-maintainer\n  via: gh\n  method: rebase\n", nil, true, "", "boss", "maintain", false, "merged", nil, "gh pr merge 7 --repo acme/widget --rebase"},
		{"writer is not maintainer", "merge:\n  who: any-maintainer\n", nil, true, "", "dev", "write", false, "refused", merge.ErrRefused, ""},
		{"queue label", "merge:\n  via: queue\n  command: \"\"\n", nil, true, "", "author1", "", false, "queued", nil, "gh pr edit 7 --repo acme/widget --add-label ready-for-merge"},
		{"dry run", "", nil, true, "", "author1", "", true, "would-merge", nil, ""},
		{"rules fail", "profile: team\nrules:\n  review:\n    human:\n      required: 3\n", nil, true, "", "author1", "admin", false, "blocked", merge.ErrRules, ""},
		{"self-merge without another approval", "merge:\n  who: any-maintainer\n", nil, true, "", "author1", "admin", false, "refused", merge.ErrRefused, ""},
		{"self-merge approved by another", "merge:\n  who: any-maintainer\n  via: gh\n  method: rebase\n", nil, true, "", "author1", "admin", false, "merged", nil, "gh pr merge 7 --repo acme/widget --rebase"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := "validate:\n  evidence: demos/<date>-<slug>/evidence/\nreview:\n  second:\n    mode: off\n    reason: test\n" + c.cfg
			k, dir := setup(t, cfg, open)
			k.A.Evidence = ""
			writeReviews(t, k, dir)
			k.PRView(7, []string{"author"}, gh.PR{Author: gh.Login{Login: "author1"}})
			reviews := []gh.Review{{Author: gh.Login{Login: "author1"}, State: "APPROVED"}}
			if !strings.HasPrefix(c.name, "self-merge without") {
				reviews = append(reviews, gh.Review{Author: gh.Login{Login: "rev1"}, State: "APPROVED"})
			}
			k.PRView(7, []string{"latestReviews"}, gh.PR{LatestReviews: reviews})
			k.On(testkit.GH("api", "user", "--jq", ".login"), c.user+"\n", 0)
			k.On(testkit.GH("api", "repos/acme/widget/collaborators/"+c.user+"/permission", "--jq", ".role_name // .permission"), c.perm+"\n", 0)
			k.On("gss feature pr --ready --merge", "queued\n", 0)
			k.On("gh pr merge 7 --repo acme/widget --rebase", "merged\n", 0)
			k.On("gh pr edit 7 --repo acme/widget --add-label ready-for-merge", "", 0)
			k.Env, k.TTY = c.env, c.tty
			if k.Env == nil {
				k.Env = map[string]string{}
			}
			out, err := merge.Merge(context.Background(), k.A, 7, merge.Options{ByUser: c.byUser, DryRun: c.dry})
			if c.errKind == nil && err != nil {
				t.Fatal(err)
			}
			if c.errKind != nil && (err == nil || !strings.Contains(err.Error(), c.errKind.Error())) {
				t.Fatalf("want %v got %v", c.errKind, err)
			}
			if out.Status != c.want {
				t.Fatalf("status %s want %s: %v %+v", out.Status, c.want, out.Checks, out.Gates)
			}
			for _, cmd := range []string{"gss feature pr --ready --merge", "gh pr merge 7 --repo acme/widget --rebase", "gh pr edit 7 --repo acme/widget --add-label ready-for-merge"} {
				if k.F.Called(cmd) != (cmd == c.ran) {
					t.Fatalf("ran %q = %v", cmd, k.F.Called(cmd))
				}
			}
			if !c.dry {
				var rec merge.Outcome
				if err := state.ReadJSON(filepath.Join(dir, "merge.json"), &rec); err != nil {
					t.Fatal("merge record not written", err)
				}
				if rec.ByUser != c.byUser {
					t.Fatal(rec.ByUser)
				}
			}
		})
	}
	if merge.DetectAgent(func(string) string { return "" }) != "" {
		t.Fatal("no agent")
	}
	bad, _, _ := shipit.Load([]byte("merge:\n  via: command\n  command: \"\"\n"))
	if _, err := merge.Command(bad, 1, "a/b"); err == nil {
		t.Fatal("via command with no command")
	}
}
