package signal

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

func TestTakeAndCompare(t *testing.T) {
	LookPath = func(s string) (string, error) {
		if s == "git" {
			return "/bin/git", nil
		}
		return "", errors.New("no")
	}
	f := &runner.Fake{Answers: map[string]runner.Result{
		"git rev-parse origin/main":                               {Stdout: "abc\n"},
		"curl -fsS -o /dev/null -w '%{http_code}' http://h/livez": {Stdout: "200"},
		"probe 7": {Exit: 2, Stderr: "down"},
	}}
	cfg := &shipit.Config{Verify: shipit.Verify{BaseURL: "http://h/", Health: []string{"/livez"}}}
	specs := append([]shipit.Signal{{Name: "git rev-parse origin/main", Prose: "git rev-parse origin/main"}, {Name: "the digest", Prose: "the digest pinned"}, {Name: "p", Run: "probe <PR>"}}, Specs(cfg)...)
	now := func() time.Time { return time.Unix(0, 0) }
	rs := Take(context.Background(), f, specs, "", map[string]string{"PR": "7"}, now)
	if rs[0].Output != "abc" || rs[0].Kind != "command" || rs[1].Kind != "prose" || rs[1].Ran() || rs[2].Exit != 2 || rs[2].Note != "down" || rs[3].Kind != "http" || rs[3].Output != "200" {
		t.Fatalf("%+v", rs)
	}
	base := []Reading{{Name: "a", Kind: "command", Output: "1", Stable: true}, {Name: "b", Kind: "command", Output: "x", Stable: false}}
	now2 := []Reading{{Name: "a", Kind: "command", Output: "2", Stable: true}, {Name: "b", Kind: "command", Output: "y", Stable: false}, {Name: "c", Kind: "command", Exit: 1, Note: "boom"}, {Name: "d", Kind: "prose"}}
	d := Compare(base, now2)
	if len(d) != 2 || d[0].Reason != "changed" || d[1].Reason != "failed" || d[1].Now != "boom" {
		t.Fatalf("%+v", d)
	}
	ag := Against(base, now2)
	if ag["a"] != "changed" || ag["c"] != "-" {
		t.Fatal(ag)
	}
	if IsCommand("") || IsCommand("the thing") {
		t.Fatal("prose")
	}
}
