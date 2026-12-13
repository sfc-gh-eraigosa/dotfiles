package ledger

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newL(t *testing.T) (Ledger, *clock) {
	c := &clock{t: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	return Ledger{Dir: t.TempDir(), Now: c.now}, c
}

func TestRunLifecycle(t *testing.T) {
	l, c := newL(t)
	r, err := l.Start("Add gship to the SDK!", nil, "design", "main")
	if err != nil {
		t.Fatal(err)
	}
	if r.ID != "20261212-090000-add-gship-to-the-sdk" || len(r.Stages) != 8 || r.Stages[0].State != "running" || r.Stages[0].Runs != 1 {
		t.Fatalf("%+v", r)
	}
	if _, err := l.Start("Add gship to the SDK!", nil, "", ""); err == nil {
		t.Fatal("duplicate id")
	}
	c.add(4 * time.Minute)
	if _, err := l.Update(r.ID, Event{Stage: "design", State: "done", Note: "plan in PR body"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Update(r.ID, Event{Stage: "build", State: "running", Owner: "unit-a", Note: "config pkg", Model: "sonnet", TokensIn: 1000, TokensOut: 200, USD: 0.5}); err != nil {
		t.Fatal(err)
	}
	c.add(12 * time.Minute)
	st, err := l.Report(r.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if st.Now != "running build (unit-a, 12m0s): config pkg" || st.NeedsHuman != "nothing" || st.Rows[0].Elapsed != "4m0s" {
		t.Fatalf("%+v", st)
	}
	if _, err := l.Update(r.ID, Event{Stage: "build", State: "blocked", Note: "needs a token", Blocker: "operator: mint the token"}); err != nil {
		t.Fatal(err)
	}
	st, _ = l.Report(r.ID, 5*time.Minute)
	if !strings.Contains(st.NeedsHuman, "operator: mint the token") || !strings.Contains(st.NeedsHuman, "build: needs a token") || !*st.Changed || len(st.Recent) != 1 {
		t.Fatalf("%+v", st)
	}
	c.add(time.Hour)
	st, _ = l.Report(r.ID, 10*time.Minute)
	if *st.Changed {
		t.Fatal("nothing changed in the last 10m")
	}
	if _, err := l.Update(r.ID, Event{Unblock: true, PR: "https://github.com/a/b/pull/1", Next: "review"}); err != nil {
		t.Fatal(err)
	}
	r2, _ := l.Load(r.ID)
	if len(r2.Blockers) != 0 || r2.PRs[0] != "https://github.com/a/b/pull/1" || r2.Next != "review" {
		t.Fatalf("%+v", r2)
	}
	if _, err := l.Update(r.ID, Event{Stage: "x", State: "exploded"}); err == nil {
		t.Fatal("bad state")
	}
	if _, err := l.Update("nope", Event{Stage: "x"}); err == nil {
		t.Fatal("no run")
	}
	if _, err := l.Start(" ", nil, "", ""); err == nil {
		t.Fatal("empty goal")
	}
	if l.Latest() != r.ID {
		t.Fatal(l.IDs())
	}
}

func TestParallelUpdates(t *testing.T) {
	l, _ := newL(t)
	r, _ := l.Start("parallel", []string{"build"}, "", "")
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := l.Update(r.ID, Event{Stage: fmt.Sprintf("unit-%02d", i), State: "done", Note: "ok", USD: 0.25}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	evs, _ := l.Events(r.ID)
	got, _ := l.Load(r.ID)
	if len(evs) != 24 || len(got.Stages) != 25 {
		t.Fatalf("events %d stages %d", len(evs), len(got.Stages))
	}
	c, err := l.CostOf([]string{r.ID}, Budget{USD: 10, Warn: 0.8, Stop: 1})
	if err != nil || c.Total.USD != 6 || c.Budget.Status != "ok" {
		t.Fatal(c, err)
	}
}

func TestCostBudgetAndTuning(t *testing.T) {
	l, c := newL(t)
	// three runs: test passes on sonnet cheaply twice; one run needed opus after sonnet failed
	for i, plan := range [][]Event{
		{{Stage: "test", State: "running", Model: "sonnet"}, {Stage: "test", State: "done", Model: "sonnet", USD: 1, TokensIn: 100}},
		{{Stage: "test", State: "running", Model: "sonnet"}, {Stage: "test", State: "done", Model: "sonnet", USD: 1.2, TokensIn: 120}},
		{{Stage: "test", State: "running", Model: "opus"}, {Stage: "test", State: "done", Model: "opus", USD: 6}},
		{{Stage: "build", State: "running", Model: "sonnet"}, {Stage: "build", State: "failed", Model: "sonnet", USD: 2}, {Stage: "build", State: "running", Model: "opus"}, {Stage: "build", State: "done", Model: "opus", USD: 9}},
	} {
		r, err := l.Start(fmt.Sprintf("run %d", i), []string{"test", "build"}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range plan {
			c.add(time.Second)
			if _, err := l.Update(r.ID, e); err != nil {
				t.Fatal(err)
			}
		}
	}
	ids := l.IDs()
	cost, err := l.CostOf(ids[3:], Budget{USD: 10, Warn: 0.8, Stop: 1})
	if !errors.Is(err, ErrBudget) || cost.Budget.Status != "stop" || cost.Total.USD != 11 {
		t.Fatal(cost, err)
	}
	cost, err = l.CostOf(ids[3:], Budget{USD: 13, Warn: 0.8, Stop: 1})
	if err != nil || cost.Budget.Status != "warn" {
		t.Fatal(cost.Budget, err)
	}
	cost, _ = l.CostOf(ids, Budget{})
	if cost.Budget != nil || cost.PerModel["opus"].USD != 15 || cost.PerStage["test"].Calls != 3 {
		t.Fatalf("%+v", cost)
	}
	tips := strings.Join(cost.Tuning, "\n")
	if !strings.Contains(tips, "test: sonnet passed 2/2 runs with no rework at $1.10 avg, vs opus at $6.00 avg over 1 runs") {
		t.Fatal(tips)
	}
	if !strings.Contains(tips, "build: finished on opus after another model failed in 1 of 1 runs") {
		t.Fatal(tips)
	}
	cost, _ = l.CostOf(ids, Budget{Tokens: 100, Warn: 0.8, Stop: 2})
	_ = cost
	if empty, _ := (Ledger{Dir: t.TempDir(), Now: c.now}).CostOf(nil, Budget{}); len(empty.Tuning) != 0 {
		t.Fatal("no history, no tips")
	}
}
