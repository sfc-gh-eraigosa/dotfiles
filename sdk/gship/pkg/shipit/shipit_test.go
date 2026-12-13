package shipit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func kinds(r Report) map[string][]string {
	m := map[string][]string{}
	for _, f := range r.Findings {
		m[f.Kind] = append(m[f.Kind], f.Path)
	}
	return m
}

func TestRealConfigsAreClean(t *testing.T) {
	for _, f := range []string{"testdata/example.yaml", "testdata/playground.yaml"} {
		c, r, err := LoadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Findings) != 0 {
			t.Errorf("%s: findings %+v", f, r.Findings)
		}
		if c.Profile != "solo" || c.Review.Native.Mode != "required" || len(c.Gates) != 5 {
			t.Errorf("%s: resolved %+v", f, c)
		}
	}
}

func TestRefusals(t *testing.T) {
	cases := []struct {
		name, yaml, kind, path string
	}{
		{"approval none", "merge:\n  approval: none\n", "refused", "merge.approval"},
		{"approval false", "merge:\n  approval: false\n", "refused", "merge.approval"},
		{"auto_merge", "auto_merge: true\n", "refused", "auto_merge"},
		{"nested auto_merge", "merge:\n  auto_merge: true\n", "refused", "merge.auto_merge"},
		{"skip hooks", "skip_hooks: true\n", "refused", "skip_hooks"},
		{"no verify", "workers:\n  no_verify: true\n", "refused", "workers.no_verify"},
		{"privacy", "privacy: false\n", "refused", "privacy"},
		{"gff", "gff: off\n", "refused", "gff"},
		{"review false", "review: false\n", "refused", "review"},
		{"native none", "review:\n  native: none\n", "refused", "review.native"},
		{"native mode off", "review:\n  native:\n    mode: off\n", "refused", "review.native.mode"},
		{"native mode off in rules", "rules:\n  review:\n    native:\n      mode: optional\n", "refused", "rules.review.native.mode"},
		{"second false", "review:\n  second: false\n", "refused", "review.second"},
		{"second mode bad", "review:\n  second:\n    mode: maybe\n", "invalid", "review.second.mode"},
		{"second off no reason", "review:\n  second:\n    mode: off\n", "invalid", "review.second.reason"},
		{"gates subset", "gates: [ci]\n", "refused", "gates"},
		{"gates reordered", "gates: [ci, reviews, evidence, shipped, soak]\n", "refused", "gates"},
		{"gates unknown scalar", "gates: [reviews, ci, evidence, shipped, soak, lint]\n", "invalid", "gates"},
		{"revert none", "revert: none\n", "refused", "revert"},
		{"revert steps none", "revert:\n  steps: none\n", "refused", "revert.steps"},
		{"retry 3", "retry:\n  max: 3\n", "refused", "retry.max"},
		{"retry neg", "retry:\n  max: -1\n", "invalid", "retry.max"},
		{"profile", "profile: crew\n", "invalid", "profile"},
		{"merge who", "merge:\n  who: robot\n", "invalid", "merge.who"},
		{"merge via", "merge:\n  via: carrier-pigeon\n", "invalid", "merge.via"},
		{"merge method", "merge:\n  method: octopus\n", "invalid", "merge.method"},
		{"ship when", "ship:\n  when: someday\n", "invalid", "ship.when"},
		{"require unknown", "merge:\n  require: [vibes]\n", "invalid", "merge.require"},
		{"require bad approvals", "merge:\n  require:\n    - approvals: many\n", "invalid", "merge.require"},
		{"model review dropped", "models:\n  native-review: none\n", "refused", "models.native-review"},
		{"human negative", "review:\n  human:\n    required: -2\n", "invalid", "review.human.required"},
		{"bad duration", "soak:\n  every: soon\n", "invalid", "soak.every"},
		{"unknown top", "colour: blue\n", "unknown", "colour"},
		{"unknown nested", "merge:\n  colour: blue\n", "unknown", "merge.colour"},
		{"agent may merge", "merge:\n  agent_may_merge: true\n", "refused", "merge.agent_may_merge"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, r, err := Load([]byte(c.yaml))
			if err != nil {
				t.Fatal(err)
			}
			got := kinds(r)[c.kind]
			found := false
			for _, p := range got {
				if p == c.path {
					found = true
				}
			}
			if !found {
				t.Fatalf("want %s %s, got %+v", c.kind, c.path, r.Findings)
			}
			if c.kind != "unknown" && !r.Blocking() {
				t.Fatal("refused/invalid must block")
			}
			// the rule the key tried to change still holds
			if cfg.Review.Native.Mode != "required" || cfg.Retry.Max > 2 || len(cfg.Gates) < 5 {
				t.Fatalf("waiver leaked into the resolved config: %+v", cfg)
			}
			if cfg.Review.Second.Mode != "required" && cfg.Review.Second.Reason == "" {
				t.Fatal("second review off without a reason")
			}
		})
	}
}

func TestPresets(t *testing.T) {
	solo, _, _ := Load([]byte("profile: solo\n"))
	team, _, _ := Load([]byte("profile: team\n"))
	if solo.Review.Human.Required != 0 || !solo.Review.Human.SelfApprove || solo.Merge.Who != "author" || solo.Review.Second.Mode != "required" {
		t.Fatalf("solo: %+v %+v", solo.Review, solo.Merge)
	}
	if team.Review.Human.Required != 1 || team.Review.Human.SelfApprove || !team.Review.Human.Codeowners || team.Merge.Who != "any-maintainer" || team.Review.Second.Mode != "required" {
		t.Fatalf("team: %+v %+v", team.Review, team.Merge)
	}
	var rules []string
	for _, r := range team.Merge.Require {
		rules = append(rules, r.Rule)
	}
	if strings.Join(rules, ",") != "checks,up_to_date,no_unresolved_threads,no_changes_requested,approvals" {
		t.Fatal(rules)
	}
	// explicit keys override the preset; rules: overrides the top level
	c, r, _ := Load([]byte("profile: team\nreview:\n  human:\n    required: 3\nrules:\n  review:\n    human:\n      required: 2\n  merge:\n    method: rebase\n"))
	if len(r.Findings) != 0 || c.Review.Human.Required != 2 || c.Merge.Method != "rebase" || !c.Review.Human.Codeowners {
		t.Fatalf("%+v %+v %+v", r.Findings, c.Review.Human, c.Merge)
	}
	// second review off with a reason is legitimate
	off, r2, _ := Load([]byte("review:\n  second:\n    mode: off\n    reason: interactive PR, reviewed natively\n"))
	if r2.Blocking() || off.Review.Second.Mode != "off" {
		t.Fatal(r2.Findings)
	}
}

func TestDefaultsAndExtras(t *testing.T) {
	c, r, err := Load(nil)
	if err != nil || r.Profile != "solo" || c.Profile != "solo" || len(r.Findings) != 0 || c.Merge.Via != "queue" || c.Models["triage"].Model != "opus" {
		t.Fatal(err, r)
	}
	if c.Soak.Every.D() != 10*time.Minute || c.Soak.Total.D() != 30*time.Minute || c.SoakTicks() != 3 || c.Retry.Max != 2 {
		t.Fatal(c.Soak, c.Retry)
	}
	if len(c.Review.Second.Providers) != 3 || c.Models["native-review"].Model != "opus" || c.Budget.Warn != 0.8 {
		t.Fatal(c.Review.Second.Providers, c.Models, c.Budget)
	}
	c, r, _ = Load([]byte("soak:\n  every: 10m\n  total: 5m\n"))
	if c.Soak.Total.D() != 30*time.Minute || kinds(r)["warning"][0] != "soak.total" {
		t.Fatal(c.Soak, r.Findings)
	}
	c, _, _ = Load([]byte("models:\n  review: opus/high\n  survey: haiku\n"))
	if c.Models["native-review"].Effort != "high" || c.Models["explore"].Model != "haiku" {
		t.Fatal(c.Models)
	}
	c, r, _ = Load([]byte("gates:\n  - reviews\n  - ci\n  - evidence\n  - {name: changelog, run: \"true\"}\n  - shipped\n  - soak\n"))
	if r.Blocking() || len(c.Gates) != 6 || c.Gates[3].Run != "true" {
		t.Fatal(r.Findings, c.Gates)
	}
	c, _, _ = Load([]byte("revert:\n  last_known_good:\n    - git rev-parse HEAD\n    - {name: tag, run: cat VERSION, stable: false}\n"))
	if c.Revert.LastKnownGood[0].Prose != "git rev-parse HEAD" || c.Revert.LastKnownGood[1].IsStable() {
		t.Fatal(c.Revert)
	}
	if c.EvidenceTemplate() != "shipit-evidence/" {
		t.Fatal(c.EvidenceTemplate())
	}
	c, _, _ = Load([]byte("demo:\n  path: demos/<date>-<slug>/README.md\n"))
	if c.EvidenceTemplate() != "demos/<date>-<slug>/evidence/" {
		t.Fatal(c.EvidenceTemplate())
	}
	c, _, _ = Load([]byte("validate:\n  evidence: \"out/ev (raw output)\"\n"))
	if c.EvidenceTemplate() != "out/ev/" {
		t.Fatal(c.EvidenceTemplate())
	}
}

func TestRequireParse(t *testing.T) {
	cases := []struct {
		in, want string
		err      bool
	}{
		{"checks", "checks", false},
		{"checks-green", "checks", false},
		{"up-to-date", "up_to_date", false},
		{"approvals:2", "approvals: 2", false},
		{"label:ready", "labels: ready", false},
		{"no-label:wip", "no_labels: wip", false},
		{"{approvals: 1}", "approvals: 1", false},
		{"{labels: [a, b]}", "labels: a,b", false},
		{"{no_p0_alert: \"true\"}", "no_p0_alert", false},
		{"{approvals: x}", "", true},
		{"{a: 1, b: 2}", "", true},
		{"checks:yes", "", true},
		{"[x]", "", true},
		{"{checks: yes}", "", true},
	}
	for _, c := range cases {
		var n yaml.Node
		if err := yaml.Unmarshal([]byte(c.in), &n); err != nil {
			t.Fatal(err)
		}
		r, err := ParseRequire(n.Content[0])
		if (err != nil) != c.err {
			t.Fatalf("%s: err %v", c.in, err)
		}
		if !c.err && r.String() != c.want {
			t.Fatalf("%s: %q want %q", c.in, r.String(), c.want)
		}
	}
}

func TestNormFamily(t *testing.T) {
	for in, want := range map[string]string{"Claude": "anthropic", "claude-api": "anthropic", "opus": "anthropic", "gemini-4": "google", "agy": "google",
		"grok-4": "xai", "qwen3.8:27b": "alibaba", "alibaba": "alibaba", "llama3": "meta", "gpt-6": "openai", "local": "local", "": "", "mistral": "mistral"} {
		if got := NormFamily(in); got != want {
			t.Errorf("%s: %s want %s", in, got, want)
		}
	}
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "a", "b")
	_ = os.MkdirAll(sub, 0o750)
	if _, err := Find(sub); err != ErrNotFound {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(root, ".claude"), 0o750)
	_ = os.WriteFile(filepath.Join(root, ".claude", "shipit.yaml"), []byte("profile: team\n"), 0o600)
	p, err := Find(sub)
	if err != nil || !strings.HasSuffix(p, filepath.Join(".claude", "shipit.yaml")) {
		t.Fatal(p, err)
	}
	_ = os.WriteFile(filepath.Join(root, ".shipit.yaml"), []byte("profile: solo\n"), 0o600)
	if p, _ := Find(sub); !strings.HasSuffix(p, ".shipit.yaml") || strings.Contains(p, ".claude") {
		t.Fatal(p)
	}
	c, _, err := LoadDir(sub)
	if err != nil || c.Profile != "solo" {
		t.Fatal(c, err)
	}
	if _, err := GitRoot(os.TempDir()); err == nil && !strings.HasPrefix(os.TempDir(), root) {
		t.Log("temp dir is inside a git repo; skipping the negative case")
	}
	if _, _, err := Load([]byte("a: [")); err == nil {
		t.Fatal("want parse error")
	}
}
