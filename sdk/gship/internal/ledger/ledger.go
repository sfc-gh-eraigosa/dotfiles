// Package ledger is the run ledger: one folder per /shipit run under
// .gship/runs/<id>/ with run.json (stage states) and events.jsonl (every
// update, append-only). Sub-agents write it in parallel; a per-run lock
// keeps run.json consistent. status and cost read it back.
package ledger

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"encoding/json"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/state"
)

// Stages are the eight /shipit stages, the default stage list.
var Stages = []string{"design", "build", "test", "validate", "review", "merge", "ship", "verify"}

// States a stage can be in.
var States = []string{"pending", "running", "done", "failed", "blocked"}

// Stage is one stage's current state.
type Stage struct {
	Name     string     `json:"name"`
	State    string     `json:"state"`
	Owner    string     `json:"owner,omitempty"`
	Started  *time.Time `json:"started,omitempty"`
	Ended    *time.Time `json:"ended,omitempty"`
	Note     string     `json:"note,omitempty"`
	Model    string     `json:"model,omitempty"`
	Runs     int        `json:"runs"`     // times set running
	Failures int        `json:"failures"` // times set failed
}

// Run is run.json.
type Run struct {
	ID       string    `json:"id"`
	Goal     string    `json:"goal"`
	PRs      []string  `json:"prs,omitempty"`
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"`
	Next     string    `json:"next,omitempty"`
	Blockers []string  `json:"blockers,omitempty"`
	Stages   []Stage   `json:"stages"`
}

// Event is one line of events.jsonl.
type Event struct {
	At        time.Time `json:"at"`
	Stage     string    `json:"stage,omitempty"`
	State     string    `json:"state,omitempty"`
	Owner     string    `json:"owner,omitempty"`
	Note      string    `json:"note,omitempty"`
	Next      string    `json:"next,omitempty"`
	Blocker   string    `json:"blocker,omitempty"`
	Unblock   bool      `json:"unblock,omitempty"`
	PR        string    `json:"pr,omitempty"`
	Model     string    `json:"model,omitempty"`
	TokensIn  int64     `json:"tokens_in,omitempty"`
	TokensOut int64     `json:"tokens_out,omitempty"`
	USD       float64   `json:"usd,omitempty"`
}

// Ledger is a runs folder.
type Ledger struct {
	Dir string
	Now func() time.Time
}

func (l Ledger) runDir(id string) string { return filepath.Join(l.Dir, id) }

var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// checkID refuses a run id that could leave the runs folder.
func checkID(id string) error {
	if !idRe.MatchString(id) || strings.Contains(id, "..") {
		return fmt.Errorf("%q is not a run id", id)
	}
	return nil
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 28 {
		s = strings.Trim(s[:28], "-")
	}
	if s == "" {
		s = "run"
	}
	return s
}

// Start creates a run. stages empty means all eight; first, when set, is
// marked running.
func (l Ledger) Start(goal string, stages []string, first, owner string) (*Run, error) {
	if strings.TrimSpace(goal) == "" {
		return nil, errors.New("a run needs a goal or a PR")
	}
	if len(stages) == 0 {
		stages = Stages
	}
	now := l.Now().UTC()
	r := &Run{ID: now.Format("20060102-150405") + "-" + slug(goal), Goal: goal, Created: now, Updated: now}
	if strings.Contains(goal, "/pull/") {
		r.PRs = []string{goal}
	}
	for _, s := range stages {
		r.Stages = append(r.Stages, Stage{Name: s, State: "pending"})
	}
	if err := os.MkdirAll(l.Dir, 0o750); err != nil {
		return nil, err
	}
	// Mkdir, not Stat then write: two runs started in the same second with
	// the same goal cannot both claim the folder.
	if err := os.Mkdir(l.runDir(r.ID), 0o750); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("run %s already exists", r.ID)
		}
		return nil, err
	}
	if err := state.WriteJSON(filepath.Join(l.runDir(r.ID), "run.json"), r); err != nil {
		return nil, err
	}
	if first != "" {
		return l.Update(r.ID, Event{Stage: first, State: "running", Owner: owner, Note: "started"})
	}
	return r, nil
}

// Load reads a run.
func (l Ledger) Load(id string) (*Run, error) {
	if err := checkID(id); err != nil {
		return nil, err
	}
	var r Run
	if err := state.ReadJSON(filepath.Join(l.runDir(id), "run.json"), &r); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("no run %q under %s", id, l.Dir)
		}
		return nil, err
	}
	return &r, nil
}

// Update appends an event and applies it to run.json under the run's lock.
func (l Ledger) Update(id string, e Event) (*Run, error) {
	if e.State != "" && !slices.Contains(States, e.State) {
		return nil, fmt.Errorf("--state must be one of %s", strings.Join(States, ", "))
	}
	if e.TokensIn < 0 || e.TokensOut < 0 || e.USD < 0 {
		return nil, errors.New("tokens and usd cannot be negative")
	}
	if _, err := l.Load(id); err != nil { // the run exists before its lock is made
		return nil, err
	}
	lock, err := state.Acquire(filepath.Join(l.runDir(id), "lock"), 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	r, err := l.Load(id)
	if err != nil {
		return nil, err
	}
	e.At = l.Now().UTC()
	if e.Stage != "" {
		i := slices.IndexFunc(r.Stages, func(s Stage) bool { return s.Name == e.Stage })
		if i < 0 {
			r.Stages = append(r.Stages, Stage{Name: e.Stage, State: "pending"})
			i = len(r.Stages) - 1
		}
		s := &r.Stages[i]
		if e.State != "" && e.State != s.State {
			switch e.State {
			case "running":
				s.Runs++
				t := e.At
				s.Started, s.Ended = &t, nil
			case "done", "failed", "blocked":
				t := e.At
				s.Ended = &t
				if e.State == "failed" {
					s.Failures++
				}
			}
			s.State = e.State
		}
		if e.Owner != "" {
			s.Owner = e.Owner
		}
		if e.Note != "" {
			s.Note = e.Note
		}
		if e.Model != "" {
			s.Model = e.Model
		}
	}
	if e.Next != "" {
		r.Next = e.Next
	}
	if e.Unblock {
		r.Blockers = nil
	}
	if e.Blocker != "" {
		r.Blockers = append(r.Blockers, e.Blocker)
	}
	if e.PR != "" && !slices.Contains(r.PRs, e.PR) {
		r.PRs = append(r.PRs, e.PR)
	}
	r.Updated = e.At
	line, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	if err := state.AppendLine(filepath.Join(l.runDir(id), "events.jsonl"), line); err != nil {
		return nil, err
	}
	return r, state.WriteJSON(filepath.Join(l.runDir(id), "run.json"), r)
}

// Events reads a run's events.
func (l Ledger) Events(id string) ([]Event, error) {
	if err := checkID(id); err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(l.runDir(id), "events.jsonl")) // #nosec G304 -- gship's own ledger
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}

// IDs lists the runs, oldest first.
func (l Ledger) IDs() []string {
	ents, _ := os.ReadDir(l.Dir)
	var ids []string
	for _, e := range ents {
		if e.IsDir() {
			if _, err := os.Stat(filepath.Join(l.Dir, e.Name(), "run.json")); err == nil {
				ids = append(ids, e.Name())
			}
		}
	}
	sort.Strings(ids)
	return ids
}

// Latest is the newest run id, or "".
func (l Ledger) Latest() string {
	ids := l.IDs()
	if len(ids) == 0 {
		return ""
	}
	return ids[len(ids)-1]
}

// Row is one status table row.
type Row struct {
	Stage   string `json:"stage"`
	State   string `json:"state"`
	Who     string `json:"who,omitempty"`
	Elapsed string `json:"elapsed,omitempty"`
	Note    string `json:"note,omitempty"`
}

// Status is what `gship status` prints for a run.
type Status struct {
	ID         string   `json:"id"`
	Goal       string   `json:"goal"`
	PRs        []string `json:"prs,omitempty"`
	Rows       []Row    `json:"rows"`
	Now        string   `json:"now"`
	NeedsHuman string   `json:"needs_human"`
	Since      string   `json:"since,omitempty"`
	Changed    *bool    `json:"changed,omitempty"`
	Recent     []Event  `json:"recent,omitempty"`
}

// Report builds the status at now; since > 0 adds the events in that window.
func (l Ledger) Report(id string, since time.Duration) (*Status, error) {
	r, err := l.Load(id)
	if err != nil {
		return nil, err
	}
	now := l.Now().UTC()
	st := &Status{ID: r.ID, Goal: r.Goal, PRs: r.PRs}
	var running, blocked, failed []string
	for _, s := range r.Stages {
		row := Row{Stage: s.Name, State: s.State, Who: s.Owner, Note: s.Note}
		if s.Started != nil {
			end := now
			if s.Ended != nil {
				end = *s.Ended
			}
			row.Elapsed = end.Sub(*s.Started).Round(time.Second).String()
		}
		st.Rows = append(st.Rows, row)
		switch s.State {
		case "running":
			running = append(running, fmt.Sprintf("%s (%s, %s): %s", s.Name, firstOf(s.Owner, "?"), row.Elapsed, s.Note))
		case "blocked":
			blocked = append(blocked, s.Name+": "+s.Note)
		case "failed":
			failed = append(failed, s.Name+": "+s.Note)
		}
	}
	switch {
	case len(running) > 0:
		st.Now = "running " + strings.Join(running, "; ")
	case len(failed) > 0:
		st.Now = "failed " + strings.Join(failed, "; ")
	case allDone(r.Stages):
		st.Now = "all stages done"
	default:
		st.Now = "idle; next: " + firstOf(r.Next, "(none recorded)")
	}
	human := append(append([]string{}, r.Blockers...), blocked...)
	st.NeedsHuman = "nothing"
	if len(human) > 0 {
		st.NeedsHuman = strings.Join(human, "; ")
	}
	if since > 0 {
		evs, err := l.Events(id)
		if err != nil {
			return nil, err
		}
		cut := now.Add(-since)
		for _, e := range evs {
			if e.At.After(cut) {
				st.Recent = append(st.Recent, e)
			}
		}
		ch := len(st.Recent) > 0
		st.Changed, st.Since = &ch, since.String()
	}
	return st, nil
}

func allDone(ss []Stage) bool {
	for _, s := range ss {
		if s.State != "done" {
			return false
		}
	}
	return len(ss) > 0
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
