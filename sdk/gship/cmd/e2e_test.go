package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/app"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/gates"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/gh"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/signal"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/testkit"
)

const e2eConfig = `# test repo
profile: solo
validate:
  evidence: "demos/<date>-<slug>/evidence/"
review:
  second:
    providers:
      - {name: grok, family: xai, command: "grok -p", max_prompt_kb: 20, timeout: 1m}
verify:
  run:
    - {name: ready, run: "probe ready"}
revert:
  last_known_good:
    - {name: ready, run: "probe ready"}
ship:
  rules:
    - paths: ["**"]
      shipped: "merged"
budget:
  usd: 5
hazards:
  - "never pkill -f"
checks:
  - {name: unit, run: go test ./...}
`

type e2e struct {
	t     *testing.T
	dir   string
	fake  *runner.Fake
	clock *testkit.Clock
	env   map[string]string
}

func newE2E(t *testing.T) *e2e {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	files := map[string]string{
		".shipit.yaml":                      e2eConfig,
		"AGENTS.md":                         "# Repo\nWork in gss feature workers; merge with gss feature pr --ready --merge.\nEvery PR ships demos/.\n\n## Hazards\n- never pkill -f\n- run each gss command alone\n\n## Health\nserves /livez and /readyz\n",
		"Makefile":                          "test:\n\tgo test ./...\nlint:\n\tgolangci-lint run\n",
		"demos/2026-12-12-x/evidence/a.txt": "evidence\n",
	}
	for p, c := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		_ = os.MkdirAll(filepath.Dir(full), 0o750)
		if err := os.WriteFile(full, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e := &e2e{t: t, dir: dir, fake: &runner.Fake{Answers: map[string]runner.Result{}}, clock: &testkit.Clock{T: testkit.T0}, env: map[string]string{}}
	e.on(testkit.GH("api", "repos/acme/widget/pulls/7/files", "--paginate", "--jq", ".[].filename"), "app.go\ndemos/2026-12-12-x/README.md\ndemos/2026-12-12-x/evidence/a.txt\n", 0)
	e.on("probe ready", "ok\n", 0)
	signal.LookPath = func(s string) (string, error) {
		if s == "probe" {
			return "/bin/probe", nil
		}
		return "", errors.New("no")
	}
	return e
}

func (e *e2e) on(cmd, out string, exit int) {
	e.fake.Answers[cmd] = runner.Result{Stdout: out, Exit: exit}
}

func (e *e2e) factory(g *Globals) (*app.App, error) {
	a, err := app.New(e.dir, firstOf(g.Repo, testkit.Repo), g.File)
	if err != nil {
		return nil, err
	}
	a.R = e.fake
	a.GH = &gh.Client{R: e.fake, Repo: firstOf(g.Repo, testkit.Repo), Dir: a.Root}
	a.Now = e.clock.Now
	a.LookPath = func(b string) (string, error) {
		if b == "grok" {
			return "/bin/grok", nil
		}
		return "", errors.New("no")
	}
	a.Getenv = func(s string) string { return e.env[s] }
	a.IsTTY = func() bool { return false }
	return a, nil
}

// run executes gship with args and returns stdout and the exit code main
// would use.
func (e *e2e) run(args ...string) (string, int) {
	e.t.Helper()
	root := NewRootCmd(e.factory)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(args)
	err := root.Execute()
	code := 0
	switch {
	case err == nil:
	case errors.Is(err, ErrDrift):
		code = 3
	case errors.Is(err, ErrUsage):
		code = 2
	default:
		code = 1
	}
	if err != nil {
		out.WriteString("\nERR " + err.Error())
	}
	return out.String(), code
}

func (e *e2e) must(want int, args ...string) string {
	e.t.Helper()
	out, code := e.run(args...)
	if code != want {
		e.t.Fatalf("gship %v: exit %d want %d\n%s", args, code, want, out)
	}
	return out
}

func TestE2E(t *testing.T) {
	e := newE2E(t)
	t.Chdir(e.dir)

	// config
	out := e.must(0, "config", "check")
	if !strings.Contains(out, "(profile solo)") || !strings.Contains(out, "OK: 0 refused") {
		t.Fatal(out)
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	_ = os.WriteFile(bad, []byte("merge:\n  approval: none\nwhat: 1\n"), 0o600)
	out = e.must(2, "config", "check", "--file", bad, "--json")
	var chk struct {
		OK       bool `json:"ok"`
		Findings []struct{ Kind, Path string }
	}
	if err := json.Unmarshal([]byte(strings.Split(out, "\nERR")[0]), &chk); err != nil || chk.OK || len(chk.Findings) != 2 {
		t.Fatal(out, err)
	}
	out = e.must(0, "config", "init", "--stdout")
	for _, want := range []string{"never pkill -f", "make test", "\"/readyz\"", "gss feature pr --ready --merge", "demos/<date>-<slug>/evidence/"} {
		if !strings.Contains(out, want) {
			t.Fatalf("init lacks %q:\n%s", want, out)
		}
	}
	e.must(2, "config", "init")
	_ = os.Remove(filepath.Join(e.dir, ".shipit.yaml"))
	out = e.must(0, "config", "init")
	if !strings.Contains(out, "keys: profile, workers, merge, demo, validate, checks, verify, hazards") {
		t.Fatal(out)
	}
	e.must(0, "config", "check")
	_ = os.WriteFile(filepath.Join(e.dir, ".shipit.yaml"), []byte(e2eConfig), 0o600)

	// providers, models, brief
	out = e.must(0, "providers", "pick", "--author", "claude")
	if !strings.Contains(out, "chosen: grok") {
		t.Fatal(out)
	}
	e.must(1, "providers", "pick", "--author", "grok")
	out = e.must(0, "models")
	if !strings.Contains(out, "native-review  opus") {
		t.Fatal(out)
	}

	// ledger
	id := strings.TrimSpace(e.must(0, "run", "start", "ship gship", "--stage", "design", "--owner", "main"))
	out = e.must(0, "brief", "build", "--run", id)
	for _, want := range []string{"Worktree: " + e.dir, "gship run update " + id + " --stage build --state running", "Hazard: never pkill", "Report: files changed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("brief lacks %q:\n%s", want, out)
		}
	}
	e.must(2, "brief", "nap")
	e.clock.Advance(3 * time.Minute)
	e.must(0, "run", "update", id, "--stage", "design", "--state", "done", "--note", "plan written", "--model", "haiku", "--usd", "0.1")
	e.must(0, "run", "update", id, "--stage", "build", "--state", "running", "--owner", "unit-a", "--note", "cmd layer", "--model", "sonnet", "--usd", "4.2")
	e.must(2, "run", "update", id)
	e.clock.Advance(5 * time.Minute)
	out = e.must(0, "status", "--since", "10m")
	if !strings.Contains(out, "now: running build (unit-a, 5m0s): cmd layer") || !strings.Contains(out, "needs a human: nothing") || !strings.Contains(out, "design    done") {
		t.Fatal(out)
	}
	out = e.must(0, "cost", id) // $4.30 of $5: warn (86%), not stop
	if !strings.Contains(out, "budget: 86% of the usd cap: warn") {
		t.Fatal(out)
	}
	e.must(0, "run", "update", id, "--stage", "build", "--state", "done", "--usd", "1")
	out = e.must(1, "cost", id)
	if !strings.Contains(out, ": stop") {
		t.Fatal(out)
	}
	out = e.must(0, "status", "--all", "--json")
	if !strings.Contains(out, `"needs_human": "nothing"`) {
		t.Fatal(out)
	}

	// reviews: native by claude (faked), second by grok, triage, gate
	e.on(testkit.GH("pr", "view", "7", "--repo", "acme/widget", "--json", "headRefOid"), `{"headRefOid":"abc1234def"}`, 0)
	view := gh.PR{Number: 7, State: "OPEN", HeadRefOid: "abc1234def", HeadRefName: "f", MergeStateStatus: "CLEAN", Author: gh.Login{Login: "me"},
		StatusCheckRollup: []gh.Check{{Typename: "CheckRun", Name: "test", Status: "COMPLETED", Conclusion: "SUCCESS"}}}
	b, _ := json.Marshal(view)
	e.on(testkit.GH("pr", "view", "7", "--repo", "acme/widget", "--json", strings.Join(gates.Fields, ",")), string(b), 0)
	e.on("claude -p --model opus", `{"verdict":"changes","concerns":[{"file":"app.go","line":3,"text":"bug"}]}`, 0)
	e.on("gh pr diff 7 --repo acme/widget", "diff --git a/app.go b/app.go\n@@ -1 +1 @@\n+x\n", 0)
	e.on("grok -p", `{"verdict":"approve","concerns":[]}`, 0)
	out = e.must(0, "review", "run", "7", "--stage", "native", "--wait", "--run", id, "--tokens-in", "900", "--usd", "0.3")
	if !strings.Contains(out, "PR body line: native review by claude (opus, high) at abc1234: 1 concerns") {
		t.Fatal(out)
	}
	e.must(0, "review", "run", "https://github.com/acme/widget/pull/7", "--stage", "second", "--wait")
	out = e.must(0, "review", "status", "7")
	if !strings.Contains(out, "not triaged") || !strings.Contains(out, "reviews gate: fail") {
		t.Fatal(out)
	}
	e.must(2, "review", "triage", "7", "--stage", "native", "--fixed", "0", "--rejected", "0")
	e.must(0, "review", "triage", "7", "--stage", "native", "--fixed", "1", "--rejected", "0")
	e.must(2, "review", "skip", "7", "--stage", "native", "--reason", "x", "--by-user", "me")
	e.must(2, "review", "run", "7", "--stage", "third", "--wait")
	out = e.must(0, "gates", "7", "--only", "reviews,evidence", "--json")
	var rep gates.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil || !rep.OK || len(rep.BodyLines) != 2 || !strings.Contains(rep.BodyLines[0], "at abc1234") {
		t.Fatal(out, err)
	}
	// a new head after the reviews fails the gate until it is re-recorded
	e.on(testkit.GH("pr", "view", "7", "--repo", "acme/widget", "--json", "headRefOid"), `{"headRefOid":"fff9999"}`, 0)
	view.HeadRefOid = "fff9999"
	b, _ = json.Marshal(view)
	e.on(testkit.GH("pr", "view", "7", "--repo", "acme/widget", "--json", strings.Join(gates.Fields, ",")), string(b), 0)
	out = e.must(1, "gates", "7", "--only", "reviews")
	if !strings.Contains(out, "head is now fff9999") {
		t.Fatal(out)
	}
	e.must(0, "review", "triage", "7", "--stage", "native", "--fixed", "1", "--rejected", "0")
	e.must(0, "review", "triage", "7", "--stage", "second", "--fixed", "0", "--rejected", "0")
	e.must(0, "gates", "7", "--only", "reviews")

	// last known good, soak, failure record, proof
	e.must(0, "lkg", "record", "--pr", "7")
	out = e.must(0, "lkg", "show", "--pr", "7")
	if !strings.Contains(out, "ok   ready") {
		t.Fatal(out)
	}
	out = e.must(0, "soak", "start", "7")
	if !strings.Contains(out, "next tick in 10m0s") {
		t.Fatal(out)
	}
	out = e.must(0, "soak", "status", "7", "--json")
	if !strings.Contains(out, `"delay_seconds": 600`) {
		t.Fatal(out)
	}
	e.clock.Advance(10 * time.Minute)
	e.on("probe ready", "", 1)
	out = e.must(3, "soak", "tick", "7")
	if !strings.Contains(out, "DIFF ready: failed") {
		t.Fatal(out)
	}
	e.must(0, "record", "fail", "7", "--gate", "soak")
	e.must(1, "record", "check", "7")
	e.must(0, "record", "stamp", "7", "--event", "restored")
	e.clock.Advance(time.Hour)
	e.on("probe ready", "ok\n", 0)
	e.must(0, "soak", "start", "7")
	for i := 0; i < 3; i++ {
		e.clock.Advance(10 * time.Minute)
		e.must(0, "soak", "tick", "7")
	}
	out = e.must(0, "record", "check", "7")
	if !strings.Contains(out, "proven") {
		t.Fatal(out)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "demos/2026-12-12-x/evidence/attempt-1/record.json")); err != nil {
		t.Fatal(err)
	}

	// merge: an agent without the user's word is refused; with it, the pre-merge gates pass
	e.on(testkit.GH("pr", "view", "7", "--repo", "acme/widget", "--json", "author"), `{"author":{"login":"me"}}`, 0)
	e.on(testkit.GH("api", "user", "--jq", ".login"), "me\n", 0)
	e.env["CLAUDECODE"] = "1"
	out = e.must(2, "merge", "7")
	if !strings.Contains(out, "pass it with --by-user") {
		t.Fatal(out)
	}
	out = e.must(0, "merge", "7", "--dry-run", "--by-user", "merge it")
	if !strings.Contains(out, "status: would-merge") || !strings.Contains(out, "merge command: gss feature pr --ready --merge") {
		t.Fatal(out)
	}
	e.on("gss feature pr --ready --merge", "queued\n", 0)
	out = e.must(0, "merge", "7", "--by-user", "merge it and ship it")
	if !strings.Contains(out, "status: queued") || !e.fake.Called("gss feature pr --ready --merge") {
		t.Fatal(out)
	}
	out = e.must(0, "version")
	if !strings.Contains(out, "gship vdev") {
		t.Fatal(out)
	}
	e.must(2, "gates", "seven")
	e.must(2, "gates", "7", "--only", "vibes")
}
