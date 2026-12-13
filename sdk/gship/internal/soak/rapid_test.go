package soak_test

import (
	"context"
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/soak"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/testkit"
)

// Re-checks run back to back must not finish a soak before soak.total.
func TestBackToBackTicksDoNotComplete(t *testing.T) {
	k := testkit.New(t, "verify:\n  run:\n    - {name: ready, run: \"probe ready\"}\n")
	k.On("probe ready", "ok\n", 0)
	dir := t.TempDir()
	if _, err := soak.Start(context.Background(), k.A, 7, dir); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		k.Clock.Advance(time.Second)
		s, _, err := soak.Do(context.Background(), k.A, 7, dir)
		if err != nil || s.Status != "running" {
			t.Fatalf("tick %d: %v %s", i, err, s.Status)
		}
	}
	k.Clock.Advance(30 * time.Minute)
	if s, _, err := soak.Do(context.Background(), k.A, 7, dir); err != nil || s.Status != "complete" {
		t.Fatal("after soak.total with enough ticks it completes", err)
	}
	// a failing last_known_good reading is never recorded as good
	k.On("probe ready", "", 1)
	if _, err := soak.RecordLKG(context.Background(), k.A, 7, dir); err == nil {
		t.Fatal("a failing reading must not be recorded as last known good")
	}
	if l, _ := soak.LoadLKG(dir); l != nil {
		t.Fatal("lkg.json written for a failing reading")
	}
}
