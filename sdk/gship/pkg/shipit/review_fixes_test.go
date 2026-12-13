package shipit

import (
	"strings"
	"testing"
	"time"
)

// Each config tries to waive a rule by a route the first version missed;
// the rule must hold in the resolved config and the report must block.
func TestWaiverBypassesRefused(t *testing.T) {
	cases := []struct {
		name, yaml string
		holds      func(c *Config) bool
	}{
		{"alias carries a waiver", "hazards:\n  - &w \"9\"\nretry:\n  max: *w\n", func(c *Config) bool { return c.Retry.Max == 2 }},
		{"merge key carries a waiver", "retry:\n  <<: {max: 99}\n", func(c *Config) bool { return c.Retry.Max == 2 }},
		{"merge key turns native review off", "review:\n  native:\n    <<: {mode: \"off\"}\n", func(c *Config) bool { return c.Review.Native.Mode == "required" }},
		{"non-string key hides a bad merge.who", "merge:\n  1: x\n  who: agent\n", func(c *Config) bool { return c.Merge.Who == "author" }},
		{"null merge", "merge: null\n", func(c *Config) bool { return c.Merge.Who == "author" && c.Merge.Via == "queue" }},
		{"never_main false", "workers:\n  never_main: false\n", func(c *Config) bool { return c.Workers["never_main"] == true }},
		{"native-review row below opus", "models:\n  native-review: {model: haiku, effort: high}\n", func(c *Config) bool { return c.Models["native-review"].Model == "opus" }},
		{"native-review effort below high", "models:\n  native-review: opus/low\n", func(c *Config) bool { return c.Models["native-review"].Effort == "high" }},
		{"triage row below opus", "models:\n  triage: {model: sonnet, effort: medium}\n", func(c *Config) bool { return c.Models["triage"].Model == "opus" }},
		{"review.native.model below the default", "review:\n  native:\n    model: haiku\n", func(c *Config) bool { return c.Review.Native.Model == "" }},
		{"hyphenated waiver key", "auto-merge: true\n", func(c *Config) bool { return true }},
		{"extra gate without run", "gates: [reviews, ci, evidence, shipped, soak, {name: lint}]\n", func(c *Config) bool { return len(c.Gates) == 5 }},
		{"negative approvals", "merge:\n  require: [\"approvals:-1\"]\n", func(c *Config) bool { return true }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, rep, err := Load([]byte(c.yaml))
			if err != nil {
				t.Fatal(err)
			}
			if !rep.Blocking() {
				t.Fatalf("not refused: %+v", rep.Findings)
			}
			if !c.holds(cfg) {
				t.Fatalf("waiver leaked: %+v %+v", cfg.Merge, cfg.Models)
			}
		})
	}
	if _, _, err := Load([]byte("<<: {retry: {max: 9}}\n")); err == nil {
		t.Fatal("a top-level merge key must be an error")
	}
}

func TestSoakCannotBeShortened(t *testing.T) {
	for _, y := range []string{"soak:\n  every: 1s\n  total: 1s\n", "soak:\n  every: 1h\n  total: 30m\n", "soak:\n  every: 0s\n"} {
		c, _, err := Load([]byte(y))
		if err != nil {
			t.Fatal(err)
		}
		if c.Soak.Total.D() < 30*time.Minute || c.Soak.Every.D() <= 0 || c.Soak.Every > c.Soak.Total {
			t.Fatalf("%q: soak %s every %s", y, c.Soak.Total.D(), c.Soak.Every.D())
		}
	}
	c, rep, _ := Load([]byte("soak:\n  every: 15m\n  total: 1h\n"))
	if c.Soak.Total.D() != time.Hour || c.Soak.Every.D() != 15*time.Minute || rep.Count("warning") != 0 {
		t.Fatal("a longer soak is kept", c.Soak, rep.Findings)
	}
}

func TestShellFillAndRepo(t *testing.T) {
	if got := FillShell("land <PR> --repo <repo>", map[string]string{"PR": "7", "repo": "x;touch p"}); got != "land 7 --repo 'x;touch p'" {
		t.Fatal(got)
	}
	if got := FillShell("<a>", map[string]string{"a": "it's"}); got != `'it'\''s'` {
		t.Fatal(got)
	}
	if got := Fill("<a> <b>", map[string]string{"a": "<b>", "b": "x"}); got != "<b> x" {
		t.Fatal("a value is not expanded twice:", got)
	}
	for s, ok := range map[string]bool{"acme/widget": true, "a-b/c.d_e": true, "x;y/z": false, "-x/y": false, "a/b/c": false, "a/..": false, "/b": false} {
		if ValidRepo(s) != ok {
			t.Errorf("ValidRepo(%q) != %v", s, ok)
		}
	}
	if SafeName("../x") || SafeName("a/b") || SafeName(".x") || !SafeName("grok") {
		t.Fatal("SafeName")
	}
	if !strings.Contains(ShellQuote(""), "''") {
		t.Fatal("empty quotes")
	}
}
