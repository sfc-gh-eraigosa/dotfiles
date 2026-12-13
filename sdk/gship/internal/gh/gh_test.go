package gh

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
)

func cmd(args ...string) string { return runner.Cmd{Name: "gh", Args: args}.String() }

func TestClient(t *testing.T) {
	f := &runner.Fake{Answers: map[string]runner.Result{
		cmd("repo", "view", "--json", "nameWithOwner", "--jq", ".nameWithOwner"):                              {Stdout: "a/b\n"},
		cmd("pr", "view", "3", "--repo", "a/b", "--json", "state,author"):                                     {Stdout: `{"state":"MERGED","author":{"login":"x","name":"Real Name"},"mergeCommit":{"oid":"0123456789"},"labels":[{"name":"L"}],"isDraft":true}`},
		cmd("api", "repos/a/b/pulls/3/files", "--paginate", "--jq", ".[].filename"):                           {Stdout: "a.go\n\nb.go\n"},
		cmd("pr", "diff", "3", "--repo", "a/b"):                                                               {Stdout: "diff"},
		cmd("api", "user", "--jq", ".login"):                                                                  {Stdout: "me\n"},
		cmd("api", "repos/a/b/collaborators/me/permission", "--jq", ".role_name // .permission"):              {Stdout: "admin\n"},
		cmd("api", "orgs/o/teams/t/members", "--paginate", "--jq", ".[].login"):                               {Stdout: "p q\n"},
		cmd("pr", "checks", "3", "--repo", "a/b", "--required", "--json", "name,bucket"):                      {Stdout: `[{"name":"test","bucket":"pass"}]`},
		cmd("api", "graphql", "-f", "query="+ThreadsQuery, "-f", "owner=a", "-f", "name=b", "-F", "number=3"): {Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"isResolved":false,"path":"x.go","comments":{"nodes":[{"author":{"login":"r"},"body":"fix\nthis"}]}}]}}}}}`},
	}}
	c := &Client{R: f}
	ctx := context.Background()
	p, err := c.View(ctx, 3, "state", "author")
	if err != nil || p.MergeOid() != "0123456789" || !p.HasLabel("l") || p.HasLabel("z") {
		t.Fatal(p, err)
	}
	log := c.TakeLog()
	if len(log) != 2 || strings.Contains(log[1].Summary, "Real Name") || !strings.Contains(log[1].Summary, "state=MERGED draft=true merge=0123456 labels=L") {
		t.Fatalf("%+v", log)
	}
	files, _ := c.Files(ctx, 3)
	again, _ := c.Files(ctx, 3)
	if len(files) != 2 || len(again) != 2 || len(c.Log()) != 1 {
		t.Fatal(files, c.Log())
	}
	if d, _ := c.Diff(ctx, 3); d != "diff" {
		t.Fatal(d)
	}
	if u, _ := c.User(ctx); u != "me" {
		t.Fatal(u)
	}
	if p, _ := c.Permission(ctx, "me"); p != "admin" {
		t.Fatal(p)
	}
	if m, _ := c.TeamMembers(ctx, "o", "t"); len(m) != 2 {
		t.Fatal(m)
	}
	r, ok := c.RequiredChecks(ctx, 3)
	r2, ok2 := c.RequiredChecks(ctx, 3)
	if !ok || !ok2 || len(r) != 1 || len(r2) != 1 {
		t.Fatal(r, ok)
	}
	if _, ok := c.RequiredChecks(ctx, 4); ok {
		t.Fatal("unknown PR has no required list")
	}
	th, err := c.Threads(ctx, 3)
	if err != nil || len(th) != 1 || th[0].IsResolved || th[0].First != "fix\n… (1 more lines)" {
		t.Fatalf("%+v %v", th, err)
	}
	if _, err := c.View(ctx, 9, "x"); err == nil || !strings.Contains(err.Error(), "exit 127") {
		t.Fatal(err)
	}
	if (PR{}).MergeOid() != "" {
		t.Fatal("no merge")
	}
}

func TestCheckOutcome(t *testing.T) {
	now := time.Now()
	cases := []struct {
		c    Check
		want string
	}{
		{Check{Typename: "CheckRun", Status: "COMPLETED", Conclusion: "SUCCESS"}, "pass"},
		{Check{Typename: "CheckRun", Status: "COMPLETED", Conclusion: "SKIPPED"}, "pass"},
		{Check{Typename: "CheckRun", Status: "COMPLETED", Conclusion: "CANCELLED"}, "fail"},
		{Check{Typename: "CheckRun", Status: "QUEUED"}, "pending"},
		{Check{Typename: "StatusContext", State: "PENDING"}, "pending"},
		{Check{Typename: "StatusContext", State: "SUCCESS"}, "pass"},
		{Check{State: "FAILURE"}, "fail"},
	}
	for _, c := range cases {
		if got := c.c.Outcome(); got != c.want {
			t.Errorf("%+v: %s want %s", c.c, got, c.want)
		}
	}
	k := Check{Context: "ctx", StartedAt: Time{now}, CompletedAt: Time{now.Add(time.Minute)}}
	if k.Label() != "ctx" || !k.When().Equal(now.Add(time.Minute)) {
		t.Fatal(k)
	}
}
