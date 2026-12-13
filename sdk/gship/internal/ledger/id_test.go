package ledger

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRunIDCannotLeaveTheRunsFolder(t *testing.T) {
	root := t.TempDir()
	l := Ledger{Dir: filepath.Join(root, "runs"), Now: time.Now}
	for _, id := range []string{"../x", "a/b", "..", "", "/etc"} {
		if _, err := l.Update(id, Event{Stage: "build", State: "running"}); err == nil {
			t.Errorf("id %q accepted", id)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "x")); err == nil {
		t.Fatal("a folder was made outside the runs folder")
	}
	r, err := l.Start("goal", nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Update(r.ID, Event{Stage: "build", USD: -1}); err == nil {
		t.Fatal("negative spend accepted")
	}
	if _, err := l.Update("no-such-run", Event{Stage: "build"}); err == nil {
		t.Fatal("unknown run accepted")
	}
	if _, err := os.Stat(filepath.Join(l.Dir, "no-such-run")); err == nil {
		t.Fatal("an unknown run got a folder")
	}
}
