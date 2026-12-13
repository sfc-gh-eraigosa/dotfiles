package state

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolve(t *testing.T) {
	files := []string{"sdk/x.go", "demos/2026-12-12-gship/README.md", "demos/2026-12-12-gship/evidence/run.txt"}
	dir, vars, err := Resolve("demos/<date>-<slug>/evidence/", files)
	if err != nil || dir != "demos/2026-12-12-gship/evidence/" || vars["date"] != "2026-12-12" || vars["slug"] != "gship" {
		t.Fatalf("got %q %v %v", dir, vars, err)
	}
	if got := Fill("demos/<date>-<slug>/evidence/attempt-<N>/", vars); got != "demos/2026-12-12-gship/evidence/attempt-<N>/" {
		t.Fatal(got)
	}
	if _, _, err := Resolve("demos/<date>-<slug>/evidence/", []string{"a.go"}); err == nil || !strings.Contains(err.Error(), "--evidence") {
		t.Fatal(err)
	}
	if _, _, err := Resolve("demos/<date>-<slug>/evidence/", []string{"demos/2026-01-01-a/evidence/x", "demos/2026-01-02-b/evidence/y"}); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Fatal(err)
	}
	if dir, _, err := Resolve("evidence", nil); err != nil || dir != "evidence/" {
		t.Fatal(dir, err)
	}
}

func TestJSONAndLock(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "a", "b.json")
	if err := WriteJSON(p, map[string]int{"x": 1}); err != nil {
		t.Fatal(err)
	}
	var m map[string]int
	if err := ReadJSON(p, &m); err != nil || m["x"] != 1 {
		t.Fatal(err, m)
	}
	lp := filepath.Join(d, "lock")
	var wg sync.WaitGroup
	var n atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := Acquire(lp, 5*time.Second)
			if err != nil {
				t.Error(err)
				return
			}
			n.Add(1)
			_ = AppendLine(filepath.Join(d, "ev.jsonl"), []byte(`{"i":1}`))
			l.Release()
		}()
	}
	wg.Wait()
	if n.Load() != 8 {
		t.Fatal(n.Load())
	}
	b, _ := os.ReadFile(filepath.Join(d, "ev.jsonl"))
	if strings.Count(string(b), "\n") != 8 {
		t.Fatal(string(b))
	}
	// a held lock times out; a stale one is broken
	l, _ := Acquire(lp, time.Second)
	if _, err := Acquire(lp, 50*time.Millisecond); err == nil {
		t.Fatal("expected held")
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(lp, old, old)
	l2, err := Acquire(lp, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	l2.Release()
	l.Release()
}
