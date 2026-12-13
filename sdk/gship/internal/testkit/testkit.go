// Package testkit builds an App over fakes: a fake runner answering gh and
// the repo's commands, a fixed clock, a temp repo root. Tests only.
package testkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/app"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/gh"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

// Repo is the fake repository every test uses.
const Repo = "acme/widget"

// T0 is the fixed clock's start.
var T0 = time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)

// Clock is a settable clock.
type Clock struct{ T time.Time }

// Now returns the clock's time.
func (c *Clock) Now() time.Time { return c.T }

// Advance moves the clock.
func (c *Clock) Advance(d time.Duration) { c.T = c.T.Add(d) }

// Kit is an App with its fakes exposed.
type Kit struct {
	A     *app.App
	F     *runner.Fake
	Clock *Clock
	Root  string
	Env   map[string]string
	TTY   bool
	Have  map[string]bool // programs LookPath finds
}

// New builds a kit over config YAML (empty = defaults) in a temp root that
// has a .git marker.
func New(t *testing.T, cfgYAML string) *Kit {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, rep, err := shipit.Load([]byte(cfgYAML))
	if err != nil {
		t.Fatal(err)
	}
	k := &Kit{F: &runner.Fake{Answers: map[string]runner.Result{}}, Clock: &Clock{T: T0}, Root: root, Env: map[string]string{}, Have: map[string]bool{}}
	k.A = &app.App{
		Cfg: cfg, Rep: rep, R: k.F, GH: &gh.Client{R: k.F, Repo: Repo, Dir: root}, Root: root, Now: k.Clock.Now,
		LookPath: func(b string) (string, error) {
			if k.Have[b] {
				return "/usr/bin/" + b, nil
			}
			return "", errors.New("not found")
		},
		Getenv: func(s string) string { return k.Env[s] },
		IsTTY:  func() bool { return k.TTY },
		Self:   "/bin/false",
	}
	return k
}

// On answers a command rendering with stdout and exit.
func (k *Kit) On(cmd, stdout string, exit int) {
	k.F.Answers[cmd] = runner.Result{Stdout: stdout, Exit: exit}
}

// OnCmd answers a Cmd.
func (k *Kit) OnCmd(c runner.Cmd, stdout string, exit int) { k.On(c.String(), stdout, exit) }

// GH renders a gh command the way the client runs it.
func GH(args ...string) string { return runner.Cmd{Name: "gh", Args: args}.String() }

// PRFiles answers the paginated files call.
func (k *Kit) PRFiles(pr int, files ...string) {
	k.On(GH("api", fmt.Sprintf("repos/%s/pulls/%d/files", Repo, pr), "--paginate", "--jq", ".[].filename"), strings.Join(files, "\n")+"\n", 0)
}

// PRView answers gh pr view for these fields with v marshalled.
func (k *Kit) PRView(pr int, fields []string, v any) {
	b, _ := json.Marshal(v)
	k.On(GH("pr", "view", fmt.Sprint(pr), "--repo", Repo, "--json", strings.Join(fields, ",")), string(b), 0)
}

// PRDiff answers gh pr diff.
func (k *Kit) PRDiff(pr int, diff string) {
	k.On(GH("pr", "diff", fmt.Sprint(pr), "--repo", Repo), diff, 0)
}

// Threads answers the review-thread query.
func (k *Kit) Threads(pr int, resolved ...bool) {
	var nodes []string
	for i, r := range resolved {
		nodes = append(nodes, fmt.Sprintf(`{"isResolved":%v,"isOutdated":false,"path":"f%d.go","comments":{"nodes":[{"author":{"login":"rev"},"body":"x"}]}}`, r, i))
	}
	owner, name, _ := strings.Cut(Repo, "/")
	k.On(GH("api", "graphql", "-f", "query="+gh.ThreadsQuery, "-F", "owner="+owner, "-F", "name="+name, "-F", fmt.Sprintf("number=%d", pr)),
		`{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[`+strings.Join(nodes, ",")+`]}}}}}`, 0)
}

// Mkdir makes a folder under the root.
func (k *Kit) Mkdir(t *testing.T, rel string) string {
	t.Helper()
	p := filepath.Join(k.Root, filepath.FromSlash(rel))
	if err := os.MkdirAll(p, 0o750); err != nil {
		t.Fatal(err)
	}
	return p
}
