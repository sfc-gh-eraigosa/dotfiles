// Package soak records the last known good state before a ship and runs
// gate 5: a first reading when the change goes live, then a re-reading every
// soak.every until soak.total has passed, each compared with the first
// reading and with last_known_good.
package soak

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/app"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/signal"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/state"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

// LKG is the last known good reading, taken before the merge.
type LKG struct {
	PR         int              `json:"pr"`
	RecordedAt time.Time        `json:"recorded_at"`
	Readings   []signal.Reading `json:"readings"`
}

// LKGPath is <state>/lkg.json.
func LKGPath(dir string) string { return filepath.Join(dir, "lkg.json") }

// LKGSpecs is what last_known_good reads: revert.last_known_good, else the
// verify signals.
func LKGSpecs(c *shipit.Config) []shipit.Signal {
	if len(c.Revert.LastKnownGood) > 0 {
		return c.Revert.LastKnownGood
	}
	return signal.Specs(c)
}

// ErrBadLKG means a last_known_good command failed: what is live now is not
// a good state to restore, so nothing is recorded.
var ErrBadLKG = errors.New("a last_known_good reading failed; not recorded")

// RecordLKG takes and stores the reading. A failing command reading is not
// a known good state: the readings come back with ErrBadLKG and the file is
// left as it was.
func RecordLKG(ctx context.Context, a *app.App, pr int, dir string) (*LKG, error) {
	l := &LKG{PR: pr, RecordedAt: a.Now().UTC(), Readings: signal.Take(ctx, a.R, LKGSpecs(a.Cfg), a.Root, vars(pr), a.Now)}
	for _, r := range l.Readings {
		if r.Ran() && r.Exit != 0 {
			return l, fmt.Errorf("%w: %s exit %d", ErrBadLKG, r.Name, r.Exit)
		}
	}
	return l, state.WriteJSON(LKGPath(dir), l)
}

// LoadLKG reads the stored reading; (nil, nil) when none.
func LoadLKG(dir string) (*LKG, error) {
	var l LKG
	err := state.ReadJSON(LKGPath(dir), &l)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

func vars(pr int) map[string]string {
	return map[string]string{"PR": fmt.Sprint(pr), "N": fmt.Sprint(pr)}
}

// Tick is one re-reading.
type Tick struct {
	At       time.Time         `json:"at"`
	Readings []signal.Reading  `json:"readings"`
	Diffs    []signal.Diff     `json:"diffs"`
	VsLKG    map[string]string `json:"vs_last_known_good,omitempty"`
}

// State is the soak file.
type State struct {
	PR        int              `json:"pr"`
	StartedAt time.Time        `json:"started_at"`
	Every     shipit.Duration  `json:"every"`
	Total     shipit.Duration  `json:"total"`
	First     []signal.Reading `json:"first"`
	Ticks     []Tick           `json:"ticks"`
	Status    string           `json:"status"` // running | complete | failed
}

// Path is <state>/soak.json.
func Path(dir string) string { return filepath.Join(dir, "soak.json") }

// Load reads the soak state; (nil, nil) when none.
func Load(dir string) (*State, error) {
	var s State
	err := state.ReadJSON(Path(dir), &s)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// ErrDrift is returned when a reading fails or drifts: restore first.
var ErrDrift = errors.New("soak re-check failed")

// Start takes the first reading. A failing first reading is a drift.
func Start(ctx context.Context, a *app.App, pr int, dir string) (*State, error) {
	specs := signal.Specs(a.Cfg)
	if len(specs) == 0 {
		return nil, errors.New("no verify signals to soak: add verify.run entries ({name, run}) or verify.base_url with verify.health")
	}
	lock, err := state.Acquire(filepath.Join(dir, "soak.lock"), 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	s := &State{PR: pr, StartedAt: a.Now().UTC(), Every: a.Cfg.Soak.Every, Total: a.Cfg.Soak.Total, Status: "running", Ticks: []Tick{}}
	s.First = signal.Take(ctx, a.R, specs, a.Root, vars(pr), a.Now)
	err = nil
	if d := signal.Compare(nil, s.First); len(d) > 0 {
		s.Status = "failed"
		s.Ticks = append(s.Ticks, Tick{At: s.StartedAt, Readings: s.First, Diffs: d})
		err = ErrDrift
	}
	if werr := state.WriteJSON(Path(dir), s); werr != nil {
		return s, errors.Join(werr, err)
	}
	return s, err
}

// Do runs one re-check and appends it. The soak completes only when
// soak.total has passed since the first reading and every re-check it
// wanted has been taken: re-checks run back to back cannot finish it early.
func Do(ctx context.Context, a *app.App, pr int, dir string) (*State, *Tick, error) {
	lock, err := state.Acquire(filepath.Join(dir, "soak.lock"), 10*time.Second)
	if err != nil {
		return nil, nil, err
	}
	defer lock.Release()
	s, err := Load(dir)
	if err != nil {
		return nil, nil, err
	}
	if s == nil {
		return nil, nil, fmt.Errorf("no soak started for PR %d (gship soak start %d)", pr, pr)
	}
	if s.Status != "running" {
		return s, nil, fmt.Errorf("soak is %s", s.Status)
	}
	lkg, err := LoadLKG(dir)
	if err != nil {
		return s, nil, fmt.Errorf("last_known_good: %w", err)
	}
	t := Tick{At: a.Now().UTC(), Readings: signal.Take(ctx, a.R, signal.Specs(a.Cfg), a.Root, vars(pr), a.Now)}
	t.Diffs = signal.Compare(s.First, t.Readings)
	if lkg != nil {
		t.VsLKG = signal.Against(lkg.Readings, t.Readings)
	}
	s.Ticks = append(s.Ticks, t)
	switch {
	case len(t.Diffs) > 0:
		s.Status = "failed"
		err = ErrDrift
	case t.At.Sub(s.StartedAt) >= s.Total.D() && len(s.Ticks) >= wantTicks(s):
		s.Status = "complete"
	}
	if werr := state.WriteJSON(Path(dir), s); werr != nil {
		return s, &t, errors.Join(werr, err)
	}
	return s, &t, err
}

func wantTicks(s *State) int {
	if s.Every <= 0 {
		return 1
	}
	return int(math.Ceil(float64(s.Total) / float64(s.Every)))
}

// Schedule is what the skill needs to wake up on time.
type Schedule struct {
	PR           int       `json:"pr"`
	Status       string    `json:"status"`
	StartedAt    time.Time `json:"started_at"`
	Every        string    `json:"every"`
	Total        string    `json:"total"`
	TicksDone    int       `json:"ticks_done"`
	TicksWanted  int       `json:"ticks_wanted"`
	NextDue      time.Time `json:"next_due,omitzero"`
	DelaySeconds int       `json:"delay_seconds"`
	Message      string    `json:"message"`
}

// Status computes the schedule at now.
func Status(s *State, now time.Time) Schedule {
	sc := Schedule{PR: s.PR, Status: s.Status, StartedAt: s.StartedAt, Every: s.Every.D().String(), Total: s.Total.D().String(), TicksDone: len(s.Ticks), TicksWanted: wantTicks(s)}
	switch s.Status {
	case "complete":
		sc.Message = fmt.Sprintf("soak complete: %d re-checks clean over %s", len(s.Ticks), s.Total.D())
	case "failed":
		sc.Message = "soak failed: restore last_known_good"
	default:
		sc.NextDue = s.StartedAt.Add(time.Duration(len(s.Ticks)+1) * s.Every.D())
		d := sc.NextDue.Sub(now)
		if d < 0 {
			d = 0
		}
		sc.DelaySeconds = int(d.Round(time.Second).Seconds())
		sc.Message = fmt.Sprintf("next tick in %s", d.Round(time.Second))
	}
	return sc
}
