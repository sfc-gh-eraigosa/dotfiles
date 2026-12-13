package runner

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestExec(t *testing.T) {
	ctx := context.Background()
	r, err := Exec{}.Run(ctx, Cmd{Name: "sh", Args: []string{"-c", "cat; echo err >&2; exit 3"}, Stdin: "in\n", Env: []string{"X=1"}})
	if err != nil || r.Exit != 3 || r.Stdout != "in\n" || r.Stderr != "err\n" || r.OK() {
		t.Fatalf("%+v %v", r, err)
	}
	r, _ = Exec{}.Run(ctx, Cmd{Name: "sh", Args: []string{"-c", "sleep 5"}, Timeout: 50 * time.Millisecond})
	if !r.TimedOut || r.Exit != 124 {
		t.Fatalf("%+v", r)
	}
	if _, err := (Exec{}).Run(ctx, Cmd{Name: "/no/such/program"}); err == nil {
		t.Fatal("want start error")
	}
}

func TestStringAndFake(t *testing.T) {
	if s := Shell("make test").String(); s != "make test" {
		t.Fatal(s)
	}
	if s := (Cmd{Name: "gh", Args: []string{"api", "a b", "it's", ""}}).String(); s != `gh api 'a b' 'it'\''s' ''` {
		t.Fatal(s)
	}
	f := &Fake{Answers: map[string]Result{"x": {Stdout: "y"}}}
	if r, _ := f.Run(context.Background(), Shell("x")); r.Stdout != "y" || !f.Called("x") {
		t.Fatal(r)
	}
	if r, _ := f.Run(context.Background(), Shell("z")); r.Exit != 127 {
		t.Fatal(r)
	}
	s := Summarize(Shell("x"), Result{Stderr: strings.Repeat("a\n", 10)}, 3)
	if !strings.HasSuffix(s.Summary, "(7 more lines)") {
		t.Fatal(s.Summary)
	}
	if h := Head(strings.Repeat("b", 500), 1); len(h) != 403 {
		t.Fatal(len(h))
	}
}
