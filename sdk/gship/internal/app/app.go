// Package app is what every gship verb shares: the resolved config, the
// command runner, the gh client, the repo root, the clock, and where a PR's
// evidence and state live.
package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/gh"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/state"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

// App carries the seams. Tests build one with fakes.
type App struct {
	Cfg      *shipit.Config
	Rep      shipit.Report
	R        runner.Runner
	GH       *gh.Client
	Root     string // git root of the working directory
	Now      func() time.Time
	LookPath func(string) (string, error)
	Getenv   func(string) string
	IsTTY    func() bool
	Self     string // path to the gship binary, for background runs

	Evidence string // --evidence override (relative to Root)
}

// New builds a production App rooted at dir.
func New(dir, repo, cfgFile string) (*App, error) {
	root, err := shipit.GitRoot(dir)
	if err != nil {
		return nil, err
	}
	var cfg *shipit.Config
	var rep shipit.Report
	if cfgFile != "" {
		cfg, rep, err = shipit.LoadFile(cfgFile)
	} else {
		cfg, rep, err = shipit.LoadDir(dir)
	}
	if err != nil {
		return nil, err
	}
	r := runner.Exec{}
	self, _ := os.Executable()
	return &App{
		Cfg: cfg, Rep: rep, R: r, GH: &gh.Client{R: r, Repo: repo, Dir: root}, Root: root,
		Now: time.Now, LookPath: exec.LookPath, Getenv: os.Getenv, IsTTY: stdinIsTTY, Self: self,
	}, nil
}

func stdinIsTTY() bool {
	st, err := os.Stdin.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// EvidenceDir resolves the PR's evidence folder (relative to Root): the
// --evidence flag, else the config template matched against the PR's
// changed files, else against this branch's local changes.
func (a *App) EvidenceDir(ctx context.Context, pr int) (string, map[string]string, error) {
	dir, vars, err := a.evidenceDir(ctx, pr)
	if err != nil {
		return "", nil, err
	}
	if _, err := state.Within(a.Root, dir); err != nil {
		return "", nil, fmt.Errorf("evidence folder: %w", err)
	}
	return dir, vars, nil
}

func (a *App) evidenceDir(ctx context.Context, pr int) (string, map[string]string, error) {
	if a.Evidence != "" {
		return strings.TrimSuffix(a.Evidence, "/") + "/", map[string]string{}, nil
	}
	tmpl := a.Cfg.EvidenceTemplate()
	var firstErr error
	if pr > 0 && a.GH != nil {
		files, err := a.GH.Files(ctx, pr)
		if err != nil {
			// Never guess from the local branch when the PR could not be
			// read: that could file this PR's state under another change.
			return "", nil, fmt.Errorf("list PR %d's files: %w", pr, err)
		}
		dir, vars, rerr := state.Resolve(tmpl, files)
		if rerr == nil {
			return dir, vars, nil
		}
		firstErr = rerr
	}
	files := a.localChanges(ctx)
	dir, vars, err := state.Resolve(tmpl, files)
	if err != nil {
		if firstErr != nil {
			return "", nil, fmt.Errorf("%v (PR files: %v)", err, firstErr)
		}
		return "", nil, err
	}
	return dir, vars, nil
}

// localChanges lists files changed on this branch against origin's default
// branch, plus untracked files.
func (a *App) localChanges(ctx context.Context) []string {
	git := func(args ...string) string {
		res, err := a.R.Run(ctx, runner.Cmd{Name: "git", Args: args, Dir: a.Root})
		if err != nil || res.Exit != 0 {
			return ""
		}
		return res.Stdout
	}
	base := strings.TrimSpace(git("rev-parse", "--abbrev-ref", "origin/HEAD"))
	if base == "" {
		base = "origin/main"
	}
	out := git("diff", "--name-only", base+"...HEAD") + "\n" + git("diff", "--name-only", "HEAD") + "\n" + git("ls-files", "--others", "--exclude-standard")
	var files []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			files = append(files, l)
		}
	}
	return files
}

// StateDir is <root>/<evidence>/.gship/<pr>.
func (a *App) StateDir(ctx context.Context, pr int) (string, error) {
	if pr <= 0 {
		return "", fmt.Errorf("PR number %d is not positive", pr)
	}
	dir, _, err := a.EvidenceDir(ctx, pr)
	if err != nil {
		return "", err
	}
	return state.Within(a.Root, filepath.ToSlash(filepath.Join(filepath.FromSlash(dir), ".gship", strconv.Itoa(pr))))
}

// RunsDir is <root>/.gship/runs.
func (a *App) RunsDir() string { return filepath.Join(a.Root, ".gship", "runs") }

// ParsePR accepts 123, #123 or a PR URL, and returns the number and the
// owner/name the URL names (if any).
func ParsePR(s string) (int, string, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if i := strings.Index(s, "/pull/"); i >= 0 {
		repo := s[:i]
		for _, p := range []string{"https://github.com/", "http://github.com/", "github.com/"} {
			repo = strings.TrimPrefix(repo, p)
		}
		num := s[i+len("/pull/"):]
		num, _, _ = strings.Cut(num, "#")
		num, _, _ = strings.Cut(num, "?")
		num, _, _ = strings.Cut(strings.Trim(num, "/"), "/")
		n, err := strconv.Atoi(num)
		if err != nil || n <= 0 {
			return 0, "", fmt.Errorf("%q is not a PR number or URL", s)
		}
		// The repo lands in gh arguments and in the config's shell
		// templates (<repo>): only GitHub's owner/name shape passes.
		if !shipit.ValidRepo(repo) {
			return 0, "", fmt.Errorf("%q does not name a GitHub owner/name", repo)
		}
		return n, repo, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, "", fmt.Errorf("%q is not a PR number or URL", s)
	}
	return n, "", nil
}
