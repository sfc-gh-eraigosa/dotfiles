package soak

import (
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

func TestStatus(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := &State{PR: 1, StartedAt: t0, Every: shipit.Duration(10 * time.Minute), Total: shipit.Duration(25 * time.Minute), Status: "running"}
	sc := Status(s, t0.Add(12*time.Minute))
	if sc.TicksWanted != 3 || sc.DelaySeconds != 0 || sc.Message != "next tick in 0s" {
		t.Fatal(sc)
	}
	s.Ticks = []Tick{{}}
	if sc := Status(s, t0.Add(12*time.Minute)); sc.DelaySeconds != 480 {
		t.Fatal(sc)
	}
	s.Every = 0
	if wantTicks(s) != 1 {
		t.Fatal("zero every")
	}
	if LKGSpecs(&shipit.Config{Verify: shipit.Verify{Run: []shipit.Signal{{Name: "a", Run: "true"}}}})[0].Name != "a" {
		t.Fatal("lkg falls back to verify signals")
	}
}
