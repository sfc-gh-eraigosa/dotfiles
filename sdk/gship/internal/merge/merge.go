// Package merge checks every pre-merge gate and rule, then who is asking,
// and only then runs the configured merge. An AI agent merges only with the
// user's word for that PR, passed as --by-user; that is never configurable.
package merge

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/app"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/gates"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/state"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

// AgentEnv are variables that mark a process as run by an AI agent harness.
var AgentEnv = []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "GEMINI_CLI", "AGY_SESSION", "ANTIGRAVITY_AGENT",
	"GROK_CLI", "GROK_SESSION", "CODEX_SANDBOX", "CODEX_HOME_SESSION", "CURSOR_AGENT", "AIDER_SESSION", "AI_AGENT", "GSHIP_AGENT"}

// ErrRefused means the merge was refused (exit 2): who is asking, or how.
var ErrRefused = errors.New("refused")

// ErrRules means a gate or rule failed (exit 1).
var ErrRules = errors.New("merge rules not met")

// Options for Merge.
type Options struct {
	ByUser string // the user's word for this PR, quoted
	DryRun bool
	Author string
}

// Outcome is the merge record, written to merge.json in the state dir.
type Outcome struct {
	PR      int             `json:"pr"`
	Actor   string          `json:"actor"`
	Agent   string          `json:"agent,omitempty"` // the variable that marked an agent
	ByUser  string          `json:"by_user,omitempty"`
	Who     string          `json:"merge_who"`
	Gates   *gates.Report   `json:"gates"`
	Checks  []string        `json:"actor_checks"`
	Command string          `json:"command,omitempty"`
	Result  *runner.Summary `json:"result,omitempty"`
	DryRun  bool            `json:"dry_run"`
	At      time.Time       `json:"at"`
	Status  string          `json:"status"` // merged | queued | would-merge | refused | blocked
}

// DetectAgent returns the first agent marker found, or "".
func DetectAgent(getenv func(string) string) string {
	for _, k := range AgentEnv {
		if getenv(k) != "" {
			return k
		}
	}
	return ""
}

// Command is the merge command the config selects.
func Command(c *shipit.Config, pr int, repo string) (runner.Cmd, error) {
	n := strconv.Itoa(pr)
	vars := map[string]string{"PR": n, "N": n, "repo": repo}
	switch c.Merge.Via {
	case "gh":
		return runner.Cmd{Name: "gh", Args: []string{"pr", "merge", n, "--repo", repo, "--" + c.Merge.Method}}, nil
	case "queue":
		if c.Merge.Command != "" {
			return runner.Shell(shipit.FillShell(c.Merge.Command, vars)), nil
		}
		return runner.Cmd{Name: "gh", Args: []string{"pr", "edit", n, "--repo", repo, "--add-label", c.Merge.Label}}, nil
	case "command":
		if c.Merge.Command == "" {
			return runner.Cmd{}, errors.New("merge.via is command but merge.command is empty")
		}
		return runner.Shell(shipit.FillShell(c.Merge.Command, vars)), nil
	}
	return runner.Cmd{}, fmt.Errorf("merge.via %q is not queue, gh or command", c.Merge.Via)
}

// Merge runs the pre-merge gates, the actor checks, then the merge.
func Merge(ctx context.Context, a *app.App, pr int, o Options) (*Outcome, error) {
	out := &Outcome{PR: pr, Who: a.Cfg.Merge.Who, ByUser: strings.TrimSpace(o.ByUser), DryRun: o.DryRun, At: a.Now().UTC()}
	rep, err := gates.Run(ctx, a, pr, gates.Options{Only: gates.PreMerge, Author: o.Author, KeepGoing: o.DryRun})
	if err != nil {
		return nil, err
	}
	out.Gates = rep

	out.Agent = DetectAgent(a.Getenv)
	refuse := func(msg string) (*Outcome, error) {
		out.Checks = append(out.Checks, "FAIL "+msg)
		out.Status = "refused"
		save(ctx, a, pr, out)
		return out, fmt.Errorf("%w: %s", ErrRefused, msg)
	}
	interactive := out.Agent == "" && a.IsTTY()
	switch {
	case a.Cfg.Merge.Who == "human-only" && !interactive:
		return refuse("merge.who is human-only: run gship merge yourself at a terminal, with no agent")
	case !interactive && out.ByUser == "":
		why := "stdin is not a terminal"
		if out.Agent != "" {
			why = "run by an agent (" + out.Agent + ")"
		}
		return refuse(why + ": an agent merges only on the user's word for this PR; pass it with --by-user \"<their words>\"")
	case interactive:
		out.Checks = append(out.Checks, "ok   a person at a terminal, no agent variables set")
	default:
		out.Checks = append(out.Checks, fmt.Sprintf("ok   the user's word, passed by %s: %q", firstOf(out.Agent, "a non-interactive caller"), out.ByUser))
	}

	if a.Cfg.Merge.Who != "human-only" {
		actor, err := a.GH.User(ctx)
		if err != nil {
			return refuse("cannot tell who is merging: " + err.Error())
		}
		out.Actor = actor
		v, err := a.GH.View(ctx, pr, "author")
		if err != nil {
			return refuse("cannot read the PR author: " + err.Error())
		}
		author := v.Author.Login
		if strings.TrimSpace(actor) == "" || strings.TrimSpace(author) == "" {
			return refuse(fmt.Sprintf("cannot tell who is merging (gh login %q, PR author %q)", actor, author))
		}
		switch a.Cfg.Merge.Who {
		case "author":
			if !strings.EqualFold(actor, author) {
				return refuse(fmt.Sprintf("merge.who is author: %s is not the PR author %s", actor, author))
			}
			out.Checks = append(out.Checks, "ok   merge.who author: "+actor+" wrote the PR")
		case "any-maintainer":
			perm, err := a.GH.Permission(ctx, actor)
			if err != nil {
				return refuse("cannot read " + actor + "'s permission: " + err.Error())
			}
			if perm != "admin" && perm != "maintain" {
				return refuse(fmt.Sprintf("merge.who is any-maintainer: %s has %s", actor, perm))
			}
			if strings.EqualFold(actor, author) {
				// The author does not merge their own PR without another
				// maintainer's approval.
				rv, err := a.GH.View(ctx, pr, "latestReviews")
				if err != nil {
					return refuse("cannot read the PR's reviews: " + err.Error())
				}
				other := ""
				for _, r := range rv.LatestReviews {
					l := r.Author.Login
					if r.State == "APPROVED" && l != "" && !strings.EqualFold(l, author) && !strings.HasSuffix(strings.ToLower(l), "[bot]") {
						other = l
						break
					}
				}
				if other == "" {
					return refuse(fmt.Sprintf("merge.who is any-maintainer: %s wrote this PR and no one else has approved it", actor))
				}
				out.Checks = append(out.Checks, fmt.Sprintf("ok   self-merge by %s, approved by %s", actor, other))
			}
			out.Checks = append(out.Checks, fmt.Sprintf("ok   merge.who any-maintainer: %s has %s", actor, perm))
		default:
			return refuse(fmt.Sprintf("merge.who %q is not author, any-maintainer or human-only", a.Cfg.Merge.Who))
		}
	}
	a.GH.TakeLog()

	cmd, err := Command(a.Cfg, pr, rep.Repo)
	if err != nil {
		return refuse(err.Error())
	}
	cmd.Dir = a.Root
	out.Command = cmd.String()
	if !rep.OK {
		out.Status = "blocked"
		save(ctx, a, pr, out)
		return out, ErrRules
	}
	if o.DryRun {
		out.Status = "would-merge"
		return out, nil
	}
	res, err := a.R.Run(ctx, cmd)
	s := runner.Summarize(cmd, res, 5)
	out.Result = &s
	if err != nil || res.Exit != 0 {
		out.Status = "blocked"
		save(ctx, a, pr, out)
		if err != nil {
			return out, fmt.Errorf("%w: merge command: %v", ErrRules, err)
		}
		return out, fmt.Errorf("%w: merge command exit %d", ErrRules, res.Exit)
	}
	out.Status = "merged"
	if a.Cfg.Merge.Via == "queue" {
		out.Status = "queued"
	}
	save(ctx, a, pr, out)
	return out, nil
}

func save(ctx context.Context, a *app.App, pr int, o *Outcome) {
	if o.DryRun {
		return
	}
	if dir, err := a.StateDir(ctx, pr); err == nil {
		_ = state.WriteJSON(filepath.Join(dir, "merge.json"), o)
	}
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
