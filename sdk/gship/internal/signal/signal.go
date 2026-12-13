// Package signal takes readings: it runs each configured signal (a command,
// or a health path under verify.base_url) and keeps what it printed, so two
// readings can be compared byte for byte.
package signal

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

// Reading is one signal's value at one time.
type Reading struct {
	Name   string    `json:"name"`
	Kind   string    `json:"kind"` // command | http | prose
	Cmd    string    `json:"cmd,omitempty"`
	Exit   int       `json:"exit"`
	Output string    `json:"output,omitempty"`
	Stable bool      `json:"stable"`
	Note   string    `json:"note,omitempty"`
	At     time.Time `json:"at"`
}

// Ran reports whether the reading came from running something.
func (r Reading) Ran() bool { return r.Kind != "prose" }

// OK reports a reading that ran and exited 0.
func (r Reading) OK() bool { return r.Ran() && r.Exit == 0 }

// LookPath is the seam for "is this word a program"; tests replace it.
var LookPath = exec.LookPath

// IsCommand decides whether a string signal is a command: its first word
// must be a program on PATH. Prose ("the digest pinned in …") is recorded
// for a person to read, never run.
func IsCommand(s string) bool {
	f := strings.Fields(s)
	if len(f) == 0 || proseWords[strings.ToLower(f[0])] {
		return false
	}
	_, err := LookPath(f[0])
	return err == nil
}

// proseWords are programs whose names also open English sentences, or that
// change things: a string signal starting with one is prose, never run
// ("make sure the pin…", "find the digest…"). Write {name, run} to run one.
var proseWords = map[string]bool{
	"make": true, "find": true, "kill": true, "rm": true, "mv": true, "cp": true, "write": true, "wall": true, "yes": true,
	"time": true, "watch": true, "sudo": true, "su": true, "shutdown": true, "reboot": true, "touch": true, "dd": true,
	"chmod": true, "chown": true, "ln": true, "mkdir": true, "rmdir": true, "install": true, "sh": true, "bash": true,
	"zsh": true, "eval": true, "exec": true, "nohup": true, "at": true, "crontab": true, "systemctl": true, "ssh": true,
	"scp": true, "sync": true, "set": true, "do": true, "run": true, "use": true, "check": true, "read": true,
	"see": true, "wait": true, "test": true, "true": true, "false": true, "env": true, "export": true, "unset": true,
}

// Specs returns the verify signals: verify.run, then one per health path
// when verify.base_url is set.
func Specs(c *shipit.Config) []shipit.Signal {
	out := append([]shipit.Signal(nil), c.Verify.Run...)
	if c.Verify.BaseURL != "" {
		for _, h := range c.Verify.Health {
			url := strings.TrimSuffix(c.Verify.BaseURL, "/") + "/" + strings.TrimPrefix(h, "/")
			out = append(out, shipit.Signal{Name: "health " + h, Run: "curl -fsS -o /dev/null -w '%{http_code}' " + shipit.ShellQuote(url)})
		}
	}
	return out
}

// Take runs every signal in dir with vars filled into commands.
func Take(ctx context.Context, r runner.Runner, specs []shipit.Signal, dir string, vars map[string]string, now func() time.Time) []Reading {
	out := make([]Reading, 0, len(specs))
	for _, s := range specs {
		rd := Reading{Name: s.Name, Stable: s.IsStable(), At: now().UTC()}
		run := s.Run
		if run == "" && s.Prose != "" && IsCommand(s.Prose) {
			run = s.Prose
		}
		if run == "" {
			rd.Kind, rd.Note, rd.Exit = "prose", "not a command; read and record it by hand", -1
			out = append(out, rd)
			continue
		}
		rd.Kind = "command"
		if strings.HasPrefix(s.Name, "health ") {
			rd.Kind = "http"
		}
		run = shipit.FillShell(run, vars)
		rd.Cmd = run
		c := runner.Shell(run)
		c.Dir = dir
		c.Timeout = 2 * time.Minute
		res, err := r.Run(ctx, c)
		rd.Exit = res.Exit
		rd.Output = runner.Head(strings.TrimSpace(res.Stdout), 40)
		if err != nil {
			rd.Note = err.Error()
			if rd.Exit == 0 {
				rd.Exit = -1 // it did not run: never a pass
			}
		} else if res.Exit != 0 {
			rd.Note = runner.Head(strings.TrimSpace(res.Stderr), 3)
		}
		out = append(out, rd)
	}
	return out
}

// Diff is how a reading differs from a baseline.
type Diff struct {
	Name   string `json:"name"`
	Reason string `json:"reason"` // failed | changed | missing
	Was    string `json:"was,omitempty"`
	Now    string `json:"now,omitempty"`
}

// Compare returns the signals that fail now, or (when stable) changed since
// base. Prose readings are never compared.
func Compare(base, now []Reading) []Diff {
	idx := map[string]Reading{}
	for _, b := range base {
		idx[b.Name] = b
	}
	var out []Diff
	seen := map[string]bool{}
	for _, n := range now {
		seen[n.Name] = true
	}
	for _, b := range base {
		if b.Ran() && !seen[b.Name] {
			out = append(out, Diff{Name: b.Name, Reason: "missing", Was: b.Output})
		}
	}
	for _, n := range now {
		if !n.Ran() {
			continue
		}
		if n.Exit != 0 {
			out = append(out, Diff{Name: n.Name, Reason: "failed", Now: firstLine(n.Note, n.Output)})
			continue
		}
		b, ok := idx[n.Name]
		if !ok || !b.Ran() {
			continue
		}
		if n.Stable && b.Output != n.Output {
			out = append(out, Diff{Name: n.Name, Reason: "changed", Was: b.Output, Now: n.Output})
		}
	}
	return out
}

// Against labels each reading relative to another set (last known good):
// "same", "changed" or "-" when there is nothing to compare.
func Against(ref, now []Reading) map[string]string {
	idx := map[string]Reading{}
	for _, b := range ref {
		idx[b.Name] = b
	}
	out := map[string]string{}
	for _, n := range now {
		b, ok := idx[n.Name]
		switch {
		case !ok || !b.Ran() || !n.Ran():
			out[n.Name] = "-"
		case b.Output == n.Output && b.Exit == n.Exit:
			out[n.Name] = "same"
		default:
			out[n.Name] = "changed"
		}
	}
	return out
}

func firstLine(a, b string) string {
	s := a
	if strings.TrimSpace(s) == "" {
		s = b
	}
	s, _, _ = strings.Cut(s, "\n")
	return s
}
