package app_test

import (
	"context"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/app"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/testkit"
)

func TestParsePRRefusesInjection(t *testing.T) {
	for _, s := range []string{
		"https://github.com/x;touch p;/y/pull/5", "https://github.com/-x/y/pull/5", "/pull/5", "https://github.com/a/b/c/pull/5",
	} {
		if _, _, err := app.ParsePR(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
	if n, repo, err := app.ParsePR("https://github.com/a/b/pull/9#issuecomment-1?x"); err != nil || n != 9 || repo != "a/b" {
		t.Fatal(n, repo, err)
	}
}

func TestStateDirStaysInRoot(t *testing.T) {
	for _, ev := range []string{"../outside", "/tmp/x", "a/../../b", ".git/hooks"} {
		k := testkit.New(t, "")
		k.A.Evidence = ev
		if d, err := k.A.StateDir(context.Background(), 7); err == nil {
			t.Errorf("--evidence %q gave %s", ev, d)
		}
	}
	k := testkit.New(t, "validate:\n  evidence: \"../../<slug>/\"\n")
	k.PRFiles(7, "../../x/a.txt")
	if _, err := k.A.StateDir(context.Background(), 7); err == nil {
		t.Fatal("a template that climbs out of the root must be refused")
	}
	k = testkit.New(t, "")
	k.A.Evidence = "demos/x/evidence"
	if _, err := k.A.StateDir(context.Background(), 0); err == nil {
		t.Fatal("PR 0")
	}
	if _, err := k.A.StateDir(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
}
