package record_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/record"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/signal"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/soak"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/testkit"
)

const cfg = `
validate:
  evidence: "demos/<date>-<slug>/evidence/"
record:
  path: "demos/<date>-<slug>/evidence/attempt-<N>/"
verify:
  run:
    - {name: ready, run: "probe ready"}
    - {name: revision, run: "probe rev"}
    - {name: clock, run: "date", stable: false}
revert:
  last_known_good:
    - {name: ready, run: "probe ready"}
    - {name: revision, run: "probe rev"}
    - "the digest pinned in images.lock.yaml"
`

func setup(t *testing.T) (*testkit.Kit, string) {
	k := testkit.New(t, cfg)
	k.PRFiles(9, "app.go", "demos/2026-12-12-fix/README.md", "demos/2026-12-12-fix/evidence/a.txt")
	k.On("probe ready", "ok\n", 0)
	k.On("probe rev", "rev-old\n", 0)
	k.On("date", "t0\n", 0)
	signal.LookPath = func(s string) (string, error) {
		if s == "probe" {
			return "/bin/probe", nil
		}
		return "", errors.New("no")
	}
	dir, err := k.A.StateDir(context.Background(), 9)
	if err != nil {
		t.Fatal(err)
	}
	return k, dir
}

func TestLKGSoakAndProof(t *testing.T) {
	k, dir := setup(t)
	ctx := context.Background()
	l, err := soak.RecordLKG(ctx, k.A, 9, dir)
	if err != nil || len(l.Readings) != 3 || l.Readings[2].Kind != "prose" || l.Readings[1].Output != "rev-old" {
		t.Fatalf("%+v %v", l, err)
	}
	if got, _ := soak.LoadLKG(dir); got == nil || got.Readings[0].Output != "ok" {
		t.Fatal("lkg not stored")
	}
	if !strings.HasSuffix(dir, filepath.FromSlash("demos/2026-12-12-fix/evidence/.gship/9")) {
		t.Fatal(dir)
	}

	// the ship goes live with a new revision; the readiness check fails
	k.On("probe rev", "rev-new\n", 0)
	k.On("probe ready", "", 1)
	if _, err := soak.Start(ctx, k.A, 9, dir); !errors.Is(err, soak.ErrDrift) {
		t.Fatal("a failing first reading is a drift", err)
	}
	k.Clock.Advance(time.Minute)
	at, rdir, err := record.Fail(ctx, k.A, 9, dir, record.Options{Gate: "soak", RawLog: "readyz 503\n"})
	if err != nil || at.N != 1 || strings.Join(at.Checks, ",") != "ready" || len(at.Good) != 3 {
		t.Fatalf("%+v %v", at, err)
	}
	if b, _ := os.ReadFile(filepath.Join(rdir, "raw.log")); string(b) != "readyz 503\n" {
		t.Fatal("raw log")
	}
	if !strings.HasSuffix(rdir, filepath.FromSlash("evidence/attempt-1")) {
		t.Fatal(rdir)
	}
	if _, err := record.Stamp(ctx, k.A, 9, 0, "restored"); err != nil {
		t.Fatal(err)
	}
	if _, err := record.Stamp(ctx, k.A, 9, 0, "celebrated"); err == nil {
		t.Fatal("bad event")
	}
	p, err := record.Check(ctx, k.A, 9, dir)
	if err != nil || p.Status != "no-data" {
		t.Fatal(p, err)
	}

	// the fix ships: a new soak, readiness passes at every tick
	k.Clock.Advance(time.Hour)
	k.On("probe ready", "ok\n", 0)
	s, err := soak.Start(ctx, k.A, 9, dir)
	if err != nil || s.Status != "running" {
		t.Fatal(s, err)
	}
	sc := soak.Status(s, k.Clock.T)
	if sc.DelaySeconds != 600 || sc.Message != "next tick in 10m0s" {
		t.Fatal(sc)
	}
	p, _ = record.Check(ctx, k.A, 9, dir)
	if p.Status != "passing-so-far" {
		t.Fatal(p)
	}
	for i := 0; i < 3; i++ {
		k.Clock.Advance(10 * time.Minute)
		k.On("date", "t"+string(rune('1'+i))+"\n", 0) // not stable: allowed to change
		s, tick, err := soak.Do(ctx, k.A, 9, dir)
		if err != nil {
			t.Fatal(i, err, tick.Diffs)
		}
		if tick.VsLKG["revision"] != "changed" || tick.VsLKG["ready"] != "same" {
			t.Fatal(tick.VsLKG)
		}
		if i < 2 && s.Status != "running" {
			t.Fatal(s.Status)
		}
	}
	s, _ = soak.Load(dir)
	if s.Status != "complete" || soak.Status(s, k.Clock.T).Message != "soak complete: 3 re-checks clean over 30m0s" {
		t.Fatal(s.Status, soak.Status(s, k.Clock.T))
	}
	if _, _, err := soak.Do(ctx, k.A, 9, dir); err == nil {
		t.Fatal("a finished soak takes no more ticks")
	}
	p, _ = record.Check(ctx, k.A, 9, dir)
	if p.Status != "proven" || len(p.Lines) != 4 {
		t.Fatal(p)
	}
}

func TestSoakDriftAndRetries(t *testing.T) {
	k, dir := setup(t)
	ctx := context.Background()
	if _, err := soak.Start(ctx, k.A, 9, dir); err != nil {
		t.Fatal(err)
	}
	k.Clock.Advance(10 * time.Minute)
	k.On("probe rev", "rev-rolled-back\n", 0)
	s, tick, err := soak.Do(ctx, k.A, 9, dir)
	if !errors.Is(err, soak.ErrDrift) || s.Status != "failed" || tick.Diffs[0].Name != "revision" || tick.Diffs[0].Reason != "changed" {
		t.Fatal(err, s.Status, tick.Diffs)
	}
	if soak.Status(s, k.Clock.T).Message != "soak failed: restore last_known_good" {
		t.Fatal("status")
	}
	// failure records up to retry.max (2), then stop and ask
	for n := 1; n <= 3; n++ {
		at, _, err := record.Fail(ctx, k.A, 9, dir, record.Options{Gate: "soak", Checks: []string{"revision"}, NoRead: true})
		if at.N != n {
			t.Fatal(at.N)
		}
		if (n == 3) != errors.Is(err, record.ErrRetries) {
			t.Fatalf("attempt %d: %v", n, err)
		}
	}
	p, _ := record.Check(ctx, k.A, 9, dir)
	if p.Status != "no-data" {
		t.Fatal(p)
	}
	_, _, err = record.Load(ctx, k.A, 9, 7)
	if err == nil {
		t.Fatal("no attempt 7")
	}
}

func TestFixDiffAndNoSignals(t *testing.T) {
	k, dir := setup(t)
	ctx := context.Background()
	patch := filepath.Join(t.TempDir(), "fix.patch")
	_ = os.WriteFile(patch, []byte("diff --git a/x b/x\n+fix\n"), 0o600)
	at, rdir, err := record.Fail(ctx, k.A, 9, dir, record.Options{Gate: "ci", Fix: patch, NoRead: true, Checks: []string{"ready"}})
	if err != nil || at.FixDiff != "fix.diff" {
		t.Fatal(at, err)
	}
	if b, _ := os.ReadFile(filepath.Join(rdir, "fix.diff")); !strings.Contains(string(b), "+fix") {
		t.Fatal("fix diff")
	}
	k.On("git diff origin/main -- app.go", "diff --git a/app.go b/app.go\n", 0)
	at, rdir, _ = record.Fail(ctx, k.A, 9, dir, record.Options{Gate: "ci", Fix: "app.go", NoRead: true, Checks: []string{"ready"}})
	if b, _ := os.ReadFile(filepath.Join(rdir, "fix.diff")); !strings.Contains(string(b), "app.go") || at.N != 2 {
		t.Fatal("git diff fix")
	}
	if _, err := record.Check(ctx, k.A, 9, dir); err != nil {
		t.Fatal(err)
	}
	k2 := testkit.New(t, "")
	k2.A.Evidence = "ev"
	d2, _ := k2.A.StateDir(ctx, 1)
	if _, err := soak.Start(ctx, k2.A, 1, d2); err == nil {
		t.Fatal("no verify signals must refuse to soak")
	}
	if _, _, err := soak.Do(ctx, k2.A, 1, d2); err == nil {
		t.Fatal("no soak started")
	}
}
