// Package record writes a failure record per attempt (attempt-N/) and proves,
// after a retry ships, that the check that failed passes at every soak tick.
package record

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/app"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/signal"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/soak"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/state"
)

// Attempt is attempt-N/record.json.
type Attempt struct {
	PR       int                  `json:"pr"`
	N        int                  `json:"attempt"`
	Gate     string               `json:"gate"`
	Checks   []string             `json:"failing_checks"`
	Good     []signal.Reading     `json:"last_known_good,omitempty"`
	Failing  []signal.Reading     `json:"failing,omitempty"`
	RawLog   string               `json:"raw_log,omitempty"`
	FixDiff  string               `json:"fix_diff,omitempty"`
	Times    map[string]time.Time `json:"timestamps"`
	MaxRetry int                  `json:"retry_max"`
}

// Dir resolves the record folder for attempt n: record.path with <N>, its
// other placeholders filled from the evidence folder; default
// <evidence>/attempt-<N>/.
func Dir(ctx context.Context, a *app.App, pr, n int) (string, error) {
	evid, vars, err := a.EvidenceDir(ctx, pr)
	if err != nil {
		return "", err
	}
	tmpl := a.Cfg.Record.Path
	if tmpl == "" || a.Evidence != "" {
		tmpl = evid + "attempt-<N>/"
	}
	if !strings.Contains(tmpl, "<N>") {
		return "", fmt.Errorf("record.path %q has no <N>: every attempt needs its own folder", tmpl)
	}
	vars["N"] = strconv.Itoa(n)
	p := state.Fill(tmpl, vars)
	if strings.Contains(p, "<") {
		return "", fmt.Errorf("record.path %q has a placeholder the evidence folder does not supply", a.Cfg.Record.Path)
	}
	return state.Within(a.Root, p)
}

// Next returns the next attempt number: the first N whose record.json does
// not exist yet. It probes record.path itself, so a custom layout counts the
// same way as the default attempt-<N>/.
func Next(ctx context.Context, a *app.App, pr int) (int, error) {
	for n := 1; ; n++ {
		d, err := Dir(ctx, a, pr, n)
		if err != nil {
			return 0, err
		}
		_, err = os.Stat(filepath.Join(d, "record.json"))
		if errors.Is(err, os.ErrNotExist) {
			return n, nil
		}
		if err != nil {
			return 0, err
		}
	}
}

// Options for Fail.
type Options struct {
	Gate   string
	Checks []string
	RawLog string
	Fix    string // a patch file, or a path whose diff against origin/main is taken
	NoRead bool
}

// ErrRetries means retry.max attempts are used up: stop and ask the human.
var ErrRetries = errors.New("retry.max attempts used: stop in the restored good state and ask the human")

// Fail writes the next attempt record.
func Fail(ctx context.Context, a *app.App, pr int, stateDir string, o Options) (*Attempt, string, error) {
	n, err := Next(ctx, a, pr)
	if err != nil {
		return nil, "", err
	}
	dir, err := Dir(ctx, a, pr, n)
	if err != nil {
		return nil, "", err
	}
	at := &Attempt{PR: pr, N: n, Gate: o.Gate, Checks: o.Checks, Times: map[string]time.Time{"failed": a.Now().UTC()}, MaxRetry: a.Cfg.Retry.Max}
	if lkg, _ := soak.LoadLKG(stateDir); lkg != nil {
		at.Good = lkg.Readings
	}
	if !o.NoRead {
		vars := map[string]string{"PR": strconv.Itoa(pr), "N": strconv.Itoa(pr)}
		at.Failing = signal.Take(ctx, a.R, soak.LKGSpecs(a.Cfg), a.Root, vars, a.Now)
		if len(at.Checks) == 0 {
			// The proof (record check) reads the soak's verify signals, so the
			// failing checks are named from those, not from last_known_good's.
			verify := at.Failing
			if len(a.Cfg.Revert.LastKnownGood) > 0 {
				verify = signal.Take(ctx, a.R, signal.Specs(a.Cfg), a.Root, vars, a.Now)
			}
			for _, r := range verify {
				if r.Ran() && r.Exit != 0 {
					at.Checks = append(at.Checks, r.Name)
				}
			}
		}
	}
	if o.RawLog != "" {
		at.RawLog = "raw.log"
		if err := state.WriteFile(filepath.Join(dir, "raw.log"), []byte(o.RawLog)); err != nil {
			return nil, "", err
		}
	}
	if o.Fix != "" {
		diff, err := fixDiff(ctx, a, o.Fix)
		if err != nil {
			return nil, "", err
		}
		at.FixDiff = "fix.diff"
		if err := state.WriteFile(filepath.Join(dir, "fix.diff"), []byte(diff)); err != nil {
			return nil, "", err
		}
	}
	if err := state.WriteJSON(filepath.Join(dir, "record.json"), at); err != nil {
		return nil, "", err
	}
	// retry.max counts attempts after the original ship: failure N means
	// retry N-1 failed, so failure max+1 leaves no retry.
	if n > a.Cfg.Retry.Max {
		return at, dir, ErrRetries
	}
	return at, dir, nil
}

func fixDiff(ctx context.Context, a *app.App, p string) (string, error) {
	file := p
	if !filepath.IsAbs(file) {
		file = filepath.Join(a.Root, file)
	}
	if b, err := os.ReadFile(file); err == nil { // #nosec G304 -- a path the agent names
		s := string(b)
		if strings.HasPrefix(s, "diff ") || strings.HasPrefix(s, "--- ") || strings.HasPrefix(s, "From ") {
			return s, nil
		}
	}
	res, err := a.R.Run(ctx, runner.Cmd{Name: "git", Args: []string{"diff", "origin/main", "--", p}, Dir: a.Root})
	if err != nil {
		return "", err
	}
	if res.Exit != 0 {
		return "", fmt.Errorf("git diff origin/main -- %s: exit %d", p, res.Exit)
	}
	return res.Stdout, nil
}

// Load reads attempt n (0 = the latest).
func Load(ctx context.Context, a *app.App, pr, n int) (*Attempt, string, error) {
	if n == 0 {
		next, err := Next(ctx, a, pr)
		if err != nil {
			return nil, "", err
		}
		n = next - 1
	}
	if n < 1 {
		return nil, "", fmt.Errorf("no failure recorded for PR %d", pr)
	}
	dir, err := Dir(ctx, a, pr, n)
	if err != nil {
		return nil, "", err
	}
	var at Attempt
	if err := state.ReadJSON(filepath.Join(dir, "record.json"), &at); err != nil {
		return nil, "", err
	}
	return &at, dir, nil
}

// Stamp records restored | fixed | reshipped on an attempt.
func Stamp(ctx context.Context, a *app.App, pr, n int, event string) (*Attempt, error) {
	switch event {
	case "restored", "fixed", "reshipped":
	default:
		return nil, fmt.Errorf("--event must be restored, fixed or reshipped, got %q", event)
	}
	at, dir, err := Load(ctx, a, pr, n)
	if err != nil {
		return nil, err
	}
	if at.Times == nil {
		at.Times = map[string]time.Time{}
	}
	at.Times[event] = a.Now().UTC()
	return at, state.WriteJSON(filepath.Join(dir, "record.json"), at)
}

// Proof is record check's answer.
type Proof struct {
	PR      int      `json:"pr"`
	Attempt int      `json:"attempt"`
	Checks  []string `json:"checks"`
	Status  string   `json:"status"` // proven | passing-so-far | failing | no-data
	Lines   []string `json:"lines"`
}

// Check proves the failing checks of the latest attempt pass at the soak's
// first reading and every tick after the failure.
func Check(ctx context.Context, a *app.App, pr int, stateDir string) (*Proof, error) {
	at, _, err := Load(ctx, a, pr, 0)
	if err != nil {
		return nil, err
	}
	p := &Proof{PR: pr, Attempt: at.N, Checks: at.Checks}
	if len(at.Checks) == 0 {
		return nil, fmt.Errorf("attempt %d names no failing check (record fail --check NAME)", at.N)
	}
	s, err := soak.Load(stateDir)
	if err != nil {
		return nil, err
	}
	if s == nil {
		p.Status, p.Lines = "no-data", []string{"no soak recorded yet for this PR"}
		return p, nil
	}
	failedAt := at.Times["failed"]
	if failedAt.IsZero() {
		return nil, fmt.Errorf("attempt %d has no failure time", at.N)
	}
	if !s.StartedAt.After(failedAt) {
		// Only a soak of the re-shipped change proves the fix.
		p.Status, p.Lines = "no-data", []string{"the soak on record started before the failure; start a new one after the re-ship (gship soak start)"}
		return p, nil
	}
	type when struct {
		at time.Time
		rs []signal.Reading
	}
	var all []when
	if s.StartedAt.After(at.Times["failed"]) {
		all = append(all, when{s.StartedAt, s.First})
	}
	for _, t := range s.Ticks {
		if t.At.After(at.Times["failed"]) {
			all = append(all, when{t.At, t.Readings})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })
	if len(all) == 0 {
		p.Status, p.Lines = "no-data", []string{"no soak reading after the failure"}
		return p, nil
	}
	failing := false
	for _, w := range all {
		idx := map[string]signal.Reading{}
		for _, r := range w.rs {
			idx[r.Name] = r
		}
		for _, c := range at.Checks {
			r, ok := idx[c]
			switch {
			case !ok:
				failing = true
				p.Lines = append(p.Lines, fmt.Sprintf("FAIL %s  %s: not a soak signal (add it to verify.run)", w.at.Format(time.RFC3339), c))
			case !r.OK():
				failing = true
				p.Lines = append(p.Lines, fmt.Sprintf("FAIL %s  %s: exit %d", w.at.Format(time.RFC3339), c, r.Exit))
			default:
				p.Lines = append(p.Lines, fmt.Sprintf("ok   %s  %s: exit 0", w.at.Format(time.RFC3339), c))
			}
		}
	}
	switch {
	case failing:
		p.Status = "failing"
	case s.Status == "complete":
		p.Status = "proven"
	default:
		p.Status = "passing-so-far"
	}
	return p, nil
}
