package review_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/review"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/testkit"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

func diffOf(files map[string]int) string {
	var b strings.Builder
	for _, f := range []string{"a.go", "b.go", "big.go"} {
		n, ok := files[f]
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n", f, f, f, f)
		for h := 0; h < 3; h++ {
			fmt.Fprintf(&b, "@@ -%d,1 +%d,1 @@\n", h*10, h*10)
			for i := 0; i < n; i++ {
				fmt.Fprintf(&b, "+line %d of hunk %d in %s\n", i, h, f)
			}
		}
	}
	return b.String()
}

func TestSplit(t *testing.T) {
	d := diffOf(map[string]int{"a.go": 2, "b.go": 2, "big.go": 200})
	parts := review.Split(d, 2048)
	if len(parts) < 3 {
		t.Fatalf("want several parts, got %d", len(parts))
	}
	total := 0
	for i, p := range parts {
		if len(p.Text) > 2048 {
			t.Fatalf("part %d is %d bytes", i, len(p.Text))
		}
		if !strings.HasPrefix(p.Text, "diff --git ") {
			t.Fatalf("part %d lost its file header: %q", i, p.Text[:40])
		}
		total += strings.Count(p.Text, "+line ")
	}
	if total != 3*(2+2+200) {
		t.Fatalf("lines lost or duplicated: %d", total)
	}
	if got := review.Split(diffOf(map[string]int{"a.go": 1, "b.go": 1}), 100000); len(got) != 1 || len(got[0].Files) != 2 {
		t.Fatalf("small diff should pack into one part: %+v", got)
	}
	if len(review.Split("", 1000)) != 0 {
		t.Fatal("empty diff")
	}
}

func TestParseVerdict(t *testing.T) {
	cases := []struct {
		in, verdict string
		n           int
		err         bool
	}{
		{`{"verdict":"approve","concerns":[]}`, "approve", 0, false},
		{"Looks fine.\n```json\n{\"verdict\": \"changes\", \"concerns\": [{\"file\":\"a.go\",\"line\":3,\"text\":\"nil deref\"}]}\n```", "changes", 1, false},
		{`thinking {not json} ... {"verdict":"LGTM"}`, "approve", 0, false},
		{`{"verdict":"request_changes","concerns":[{"text":"x"},{"text":"y"}]} trailing`, "changes", 2, false},
		{`{"verdict":"hmm"}`, "changes", 0, false},                                             // not clearly an approval: fails closed
		{`{"verdict":"concerns","concerns":["a.go:3: nil deref"]}`, "changes", 1, false},       // string concerns
		{`example {"verdict":"approve"} then {"verdict":"changes","concerns":7}`, "", 0, true}, // a broken last verdict is never replaced by an earlier one
		{`no json here`, "", 0, true},
		{`{"other": 1}`, "", 0, true},
	}
	for _, c := range cases {
		v, err := review.ParseVerdict(c.in)
		if (err != nil) != c.err || v.Verdict != c.verdict || len(v.Concerns) != c.n {
			t.Errorf("%q: %+v %v", c.in, v, err)
		}
	}
}

const verdictOK = `{"verdict":"approve","concerns":[]}`
const verdictTwo = `{"verdict":"changes","concerns":[{"file":"a.go","line":1,"severity":"high","text":"bug"},{"file":"b.go","text":"nit"}]}`

func kit(t *testing.T, cfg string) (*testkit.Kit, string) {
	k := testkit.New(t, cfg)
	k.A.Evidence = "ev"
	dir, err := k.A.StateDir(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	return k, dir
}

func TestNative(t *testing.T) {
	k, dir := kit(t, "")
	var gotPrompt string
	k.F.Func = func(c runner.Cmd) (runner.Result, bool) {
		if c.String() == "claude -p --model opus" {
			gotPrompt = c.Stdin
			return runner.Result{Stdout: "review text\n" + verdictTwo}, true
		}
		return runner.Result{}, false
	}
	rec, err := review.Run(context.Background(), k.A, 7, dir, review.Options{Stage: review.Native})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(gotPrompt, "/code-review high https://github.com/acme/widget/pull/7") {
		t.Fatalf("prompt: %q", gotPrompt)
	}
	if rec.Status != review.Done || len(rec.Concerns) != 2 || rec.Model != "opus" || rec.Effort != "high" {
		t.Fatalf("%+v", rec)
	}
	if rec.BodyLine != "native review by claude (opus, high): 2 concerns" {
		t.Fatal(rec.BodyLine)
	}
	if _, err := os.Stat(filepath.Join(dir, rec.Chunks[0].Raw)); err != nil {
		t.Fatal("raw output not kept", err)
	}
	g := review.Gate(k.A.Cfg, rec, nil, "anthropic", "")
	if g.OK || !strings.Contains(strings.Join(g.Lines, "\n"), "not triaged") {
		t.Fatal(g)
	}
	if _, err := review.Triage(context.Background(), k.A, 7, dir, review.Native, 1, 0, ""); err == nil {
		t.Fatal("fixed+rejected must equal the concerns")
	}
	if _, err := review.Triage(context.Background(), k.A, 7, dir, review.Native, 1, 1, ""); err == nil {
		t.Fatal("a rejection needs a note")
	}
	tr, err := review.Triage(context.Background(), k.A, 7, dir, review.Native, 1, 1, "b.go nit is style")
	if err != nil || tr.BodyLine != "native review by claude (opus, high): 2 concerns, 1 fixed, 1 rejected: b.go nit is style" {
		t.Fatal(tr, err)
	}
	// native failures
	k.F.Func = func(c runner.Cmd) (runner.Result, bool) { return runner.Result{Stdout: "no verdict"}, true }
	rec, err = review.Run(context.Background(), k.A, 7, dir, review.Options{Stage: review.Native})
	if err == nil || rec.Status != review.Failed || rec.Chunks[0].Status != "unparsed" {
		t.Fatal(rec, err)
	}
	k.F.Func = func(c runner.Cmd) (runner.Result, bool) { return runner.Result{TimedOut: true, Exit: 124}, true }
	rec, _ = review.Run(context.Background(), k.A, 7, dir, review.Options{Stage: review.Native})
	if rec.Chunks[0].Status != "timeout" {
		t.Fatal(rec.Chunks)
	}
	if _, err := review.Run(context.Background(), k.A, 7, dir, review.Options{Stage: "third"}); err == nil {
		t.Fatal("bad stage")
	}
}

func TestSecondFallsBackAndSplits(t *testing.T) {
	k, dir := kit(t, "review:\n  second:\n    parallel: 3\n    providers:\n      - {name: grok, family: xai, command: grok -p, max_prompt_kb: 2, timeout: 1m}\n      - {name: agy, family: google, command: agy -p, max_prompt_kb: 2, timeout: 1m, max_calls_per_hour: 50}\n")
	k.Have["grok"], k.Have["agy"] = true, true
	k.PRDiff(7, diffOf(map[string]int{"a.go": 2, "b.go": 2, "big.go": 60}))
	calls := map[string]int{}
	var mu sync.Mutex // the parts run in parallel
	k.F.Func = func(c runner.Cmd) (runner.Result, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch c.String() {
		case "grok -p":
			calls["grok"]++
			return runner.Result{Exit: 1, Stderr: "rate limited"}, true
		case "agy -p":
			calls["agy"]++
			if !strings.Contains(c.Stdin, "written by a model from the anthropic family") || len(c.Stdin) > 2048 {
				t.Errorf("bad prompt (%d bytes)", len(c.Stdin))
			}
			if strings.Contains(c.Stdin, "part 1 of") {
				return runner.Result{Stdout: verdictTwo}, true
			}
			return runner.Result{Stdout: verdictOK}, true
		}
		return runner.Result{}, false
	}
	rec, err := review.Run(context.Background(), k.A, 7, dir, review.Options{Stage: review.Second})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Provider != "agy" || rec.Family != "google" || rec.Status != review.Done || rec.Verdict != "changes" || len(rec.Concerns) != 2 {
		t.Fatalf("%+v", rec)
	}
	if calls["agy"] < 2 || len(rec.Chunks) != calls["agy"] {
		t.Fatalf("calls %v chunks %d", calls, len(rec.Chunks))
	}
	if rec.Attempts[0].Provider != "grok" || !strings.Contains(rec.Attempts[0].Outcome, "failed") {
		t.Fatal(rec.Attempts)
	}
	if rec.BodyLine != "second review by agy (google): 2 concerns" {
		t.Fatal(rec.BodyLine)
	}
	nat := &review.Record{Stage: review.Native, Status: review.Done, Family: "anthropic", Concerns: []review.Concern{}}
	if g := review.Gate(k.A.Cfg, nat, rec, "anthropic", ""); g.OK {
		t.Fatal("untriaged second review must fail the gate")
	}
	rec, _ = review.Triage(context.Background(), k.A, 7, dir, review.Second, 2, 0, "")
	if g := review.Gate(k.A.Cfg, nat, rec, "anthropic", ""); !g.OK {
		t.Fatal(g)
	}
	// the call quota now blocks agy: n calls already used of 50
	k.A.Cfg.Review.Second.Providers[1].MaxCallsPerHour = calls["agy"]
	rec, err = review.Run(context.Background(), k.A, 7, dir, review.Options{Stage: review.Second, Provider: "agy"})
	if err == nil || rec.Status != review.Blocked || !strings.Contains(rec.Attempts[len(rec.Attempts)-1].Outcome, "rate limit") {
		t.Fatal(rec, err)
	}
}

func TestSecondNeverAuthorFamily(t *testing.T) {
	k, dir := kit(t, "review:\n  second:\n    providers:\n      - {name: grok, family: xai, command: grok -p}\n")
	k.Have["grok"] = true
	rec, err := review.Run(context.Background(), k.A, 7, dir, review.Options{Stage: review.Second, Author: "grok"})
	if err == nil || rec.Status != review.Blocked {
		t.Fatal(rec, err)
	}
	if k.F.Called("grok -p") {
		t.Fatal("ran the author's family")
	}
	if _, err := review.Run(context.Background(), k.A, 7, dir, review.Options{Stage: review.Second, Provider: "grok", Author: "xai"}); err == nil {
		t.Fatal("forcing the author's family must fail")
	}
	if _, err := review.Run(context.Background(), k.A, 7, dir, review.Options{Stage: review.Second, Provider: "nobody"}); err == nil {
		t.Fatal("unknown provider")
	}
}

func TestSkillProviderAndIngest(t *testing.T) {
	k, dir := kit(t, "review:\n  second:\n    providers:\n      - {name: grok, family: xai, skill: conductor-second-review, host: spark}\n")
	k.PRDiff(7, diffOf(map[string]int{"a.go": 1}))
	rec, err := review.Run(context.Background(), k.A, 7, dir, review.Options{Stage: review.Second})
	if err != nil || rec.Status != review.NeedsSkill || rec.Skill != "conductor-second-review" {
		t.Fatal(rec, err)
	}
	out := filepath.Join(t.TempDir(), "out.txt")
	_ = os.WriteFile(out, []byte("grok says\n"+verdictOK), 0o600)
	rec, err = review.Ingest(context.Background(), k.A, 7, dir, review.Second, "grok", "xai", "", []string{out})
	if err != nil || rec.Status != review.Done || rec.BodyLine != "second review by grok (xai): 0 concerns" {
		t.Fatal(rec, err)
	}
	if _, err := review.Ingest(context.Background(), k.A, 7, dir, review.Second, "claude", "anthropic", "", []string{out}); err == nil {
		t.Fatal("ingest from the author's family must fail")
	}
	bad := filepath.Join(t.TempDir(), "bad.txt")
	_ = os.WriteFile(bad, []byte("nothing"), 0o600)
	if rec, err := review.Ingest(context.Background(), k.A, 7, dir, review.Second, "grok", "xai", "", []string{bad}); err == nil || rec.Status != review.Failed {
		t.Fatal(rec, err)
	}
}

func TestPolicyAndSkip(t *testing.T) {
	nat := &review.Record{Stage: review.Native, Status: review.Triaged, Family: "anthropic", Concerns: []review.Concern{{Text: "x"}}, Fixed: 1}
	cases := []struct {
		name   string
		cfg    string
		second *review.Record
		ok     bool
		line   string
	}{
		{"required, missing", "", nil, false, "no second review recorded"},
		{"off by policy", "review:\n  second:\n    mode: off\n    reason: interactive PR\n", nil, true, "skipped by policy: interactive PR"},
		{"optional, not run", "review:\n  second:\n    mode: optional\n    reason: solo repo\n", nil, false, "no second review recorded"}, // never a silent skip
		{"optional, no provider answered", "review:\n  second:\n    mode: optional\n    reason: solo repo\n", &review.Record{Stage: review.Second, Status: review.Blocked}, true, "second review skipped (optional, no provider answered): solo repo"},
		{"no family", "", &review.Record{Stage: review.Second, Status: review.Done, Provider: "x", Concerns: []review.Concern{}}, false, "names no model family"},
		{"skipped by user", "", &review.Record{Stage: review.Second, Status: review.Skipped, SkipReason: "hotfix", SkippedBy: "operator: skip it"}, true, "skipped at the user's request (operator: skip it): hotfix"},
		{"same family", "", &review.Record{Stage: review.Second, Status: review.Done, Family: "anthropic", Provider: "x", Concerns: []review.Concern{}}, false, "author's family"},
		{"running", "", &review.Record{Stage: review.Second, Status: review.Running}, false, "running"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, _, _ := shipit.Load([]byte(c.cfg))
			g := review.Gate(cfg, nat, c.second, "anthropic", "")
			if g.OK != c.ok || !strings.Contains(strings.Join(g.Lines, "\n"), c.line) {
				t.Fatalf("%+v", g)
			}
		})
	}
	if g := review.Gate(shipit.Defaults(), nil, nil, "anthropic", ""); g.OK {
		t.Fatal("no native review must fail")
	}
	k, dir := kit(t, "")
	if _, err := review.Skip(k.A, 7, dir, review.Native, "why", "me"); err != review.ErrNotWaivable {
		t.Fatal(err)
	}
	if _, err := review.Skip(k.A, 7, dir, review.Second, "", "me"); err == nil {
		t.Fatal("needs a reason")
	}
	rec, err := review.Skip(k.A, 7, dir, review.Second, "docs only", "the user: skip grok")
	if err != nil || rec.Status != review.Skipped {
		t.Fatal(rec, err)
	}
	if got, _ := review.Load(dir, review.Second); got == nil || got.BodyLine == "" {
		t.Fatal("skip must be written")
	}
	if _, err := review.Triage(context.Background(), k.A, 7, dir, review.Second, 0, 0, ""); err == nil {
		t.Fatal("a skipped review cannot be triaged")
	}
	if _, err := review.Triage(context.Background(), k.A, 7, filepath.Join(dir, "none"), review.Native, 0, 0, ""); err == nil {
		t.Fatal("no record")
	}
	if err := review.MarkRunning(k.A, 7, dir, review.Native, 42); err != nil {
		t.Fatal(err)
	}
	if r, _ := review.Load(dir, review.Native); r.PID != 42 || r.BodyLine != "native review running" {
		t.Fatal(r)
	}
	if review.Alive(-1) {
		t.Fatal("pid -1")
	}
	if !review.Alive(os.Getpid()) {
		t.Fatal("self is alive")
	}
}
