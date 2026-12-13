// Package review conducts the two model reviews and keeps their records:
// the native review (the author's family, a thinking model, the
// code-review skill) and the second review (another family, chosen by
// providers.Choose, the diff split into prompts under the size limit).
// Triage and fixing stay with the agent; gship records the counts. The
// reviews gate reads these records, never free text.
package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/app"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/providers"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/state"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

// Stages.
const (
	Native = "native"
	Second = "second"
)

// Statuses.
const (
	Running    = "running"
	Done       = "done"
	Triaged    = "triaged"
	Failed     = "failed"
	Blocked    = "blocked"
	NeedsSkill = "needs-skill"
	Skipped    = "skipped"
)

// Chunk is one prompt sent to one provider.
type Chunk struct {
	Index    int      `json:"index"`
	Files    []string `json:"files"`
	Bytes    int      `json:"bytes"`
	Exit     int      `json:"exit"`
	Status   string   `json:"status"` // ok | failed | timeout | unparsed
	Verdict  string   `json:"verdict,omitempty"`
	Concerns int      `json:"concerns"`
	Raw      string   `json:"raw,omitempty"` // file holding the raw output
	Error    string   `json:"error,omitempty"`
	Seconds  float64  `json:"seconds"`
}

// Attempt is one provider tried.
type Attempt struct {
	Provider string `json:"provider"`
	Family   string `json:"family"`
	Outcome  string `json:"outcome"`
}

// Record is a stage's review, as written to review-<stage>.json.
type Record struct {
	PR         int        `json:"pr"`
	Repo       string     `json:"repo,omitempty"`
	Stage      string     `json:"stage"`
	Status     string     `json:"status"`
	Provider   string     `json:"provider,omitempty"`
	Family     string     `json:"family,omitempty"`
	Model      string     `json:"model,omitempty"`
	Effort     string     `json:"effort,omitempty"`
	Skill      string     `json:"skill,omitempty"`
	Host       string     `json:"host,omitempty"`
	Verdict    string     `json:"verdict,omitempty"`
	Concerns   []Concern  `json:"concerns"`
	Chunks     []Chunk    `json:"chunks,omitempty"`
	Attempts   []Attempt  `json:"attempts,omitempty"`
	Fixed      int        `json:"fixed"`
	Rejected   int        `json:"rejected"`
	Note       string     `json:"note,omitempty"`
	SkipReason string     `json:"skip_reason,omitempty"`
	SkippedBy  string     `json:"skipped_by,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	PID        int        `json:"pid,omitempty"`
	TokensIn   int64      `json:"tokens_in,omitempty"`
	TokensOut  int64      `json:"tokens_out,omitempty"`
	USD        float64    `json:"usd,omitempty"`
	SHA        string     `json:"sha,omitempty"`         // the PR head the review read
	TriagedSHA string     `json:"triaged_sha,omitempty"` // the PR head when the triage was recorded
	BodyLine   string     `json:"body_line"`
}

// Path is where a stage's record lives in a PR's state dir.
func Path(dir, stage string) string { return filepath.Join(dir, "review-"+stage+".json") }

// Load reads a stage's record; (nil, nil) when there is none.
func Load(dir, stage string) (*Record, error) {
	var r Record
	err := state.ReadJSON(Path(dir, stage), &r)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Save writes the record with its body line refreshed.
func Save(dir string, r *Record, cfg *shipit.Config) error {
	r.BodyLine = BodyLine(r, cfg)
	return state.WriteJSON(Path(dir, r.Stage), r)
}

// Options for Run.
type Options struct {
	Stage    string
	Provider string // force one second-review provider
	Author   string // the author's family (default: review.native.family)
	PID      int
}

// AuthorFamily is the family that wrote the code.
func AuthorFamily(cfg *shipit.Config, flag string) string {
	if flag != "" {
		return shipit.NormFamily(flag)
	}
	if cfg.Review.Native.Family != "" {
		return shipit.NormFamily(cfg.Review.Native.Family)
	}
	return "anthropic"
}

// Run conducts one stage in the foreground and writes its record.
func Run(ctx context.Context, a *app.App, pr int, dir string, o Options) (*Record, error) {
	repo, err := a.GH.RepoName(ctx)
	if err != nil {
		return nil, err
	}
	rec := &Record{PR: pr, Repo: repo, Stage: o.Stage, Status: Running, StartedAt: a.Now().UTC(), PID: o.PID, Concerns: []Concern{}}
	switch o.Stage {
	case Native:
	case Second:
		if a.Cfg.Review.Second.Mode == "off" {
			return nil, fmt.Errorf("review.second.mode is off (%s); nothing to run", a.Cfg.Review.Second.Reason)
		}
	default:
		return nil, fmt.Errorf("--stage must be native or second, got %q", o.Stage)
	}
	rec.SHA = HeadSHA(ctx, a, pr)
	// The run writes its own running record (with its PID) first, so a
	// background parent never has to, and never overwrites a finished one.
	if err := Save(dir, rec, a.Cfg); err != nil {
		return nil, err
	}
	if o.Stage == Native {
		err = runNative(ctx, a, pr, dir, rec)
	} else {
		err = runSecond(ctx, a, pr, dir, rec, o)
	}
	if err != nil && rec.Status == Running {
		rec.Status = Failed
	}
	end := a.Now().UTC()
	rec.EndedAt = &end
	if serr := Save(dir, rec, a.Cfg); serr != nil && err == nil {
		err = serr
	}
	return rec, err
}

// HeadSHA is the PR's head commit now, or "" when gh cannot say.
func HeadSHA(ctx context.Context, a *app.App, pr int) string {
	v, err := a.GH.View(ctx, pr, "headRefOid")
	if err != nil {
		return ""
	}
	return v.HeadRefOid
}

// MarkRunning writes a running record before a background run starts.
func MarkRunning(a *app.App, pr int, dir, stage string, pid int) error {
	rec := &Record{PR: pr, Stage: stage, Status: Running, StartedAt: a.Now().UTC(), PID: pid, Concerns: []Concern{}}
	return Save(dir, rec, a.Cfg)
}

func nativeModel(cfg *shipit.Config) (model, effort string) {
	m := cfg.Models["native-review"]
	model, effort = m.Model, m.Effort
	if cfg.Review.Native.Model != "" {
		model = cfg.Review.Native.Model
	}
	if cfg.Review.Native.Effort != "" {
		effort = cfg.Review.Native.Effort
	}
	if model == "" {
		model = "opus"
	}
	if effort == "" {
		effort = "high"
	}
	return model, effort
}

const verdictSpec = `{"verdict": "approve" or "changes", "concerns": [{"file": "path", "line": 0, "severity": "high|medium|low", "text": "what is wrong and why"}]}`

func runNative(ctx context.Context, a *app.App, pr int, dir string, rec *Record) error {
	nat := a.Cfg.Review.Native
	model, effort := nativeModel(a.Cfg)
	rec.Provider, rec.Family, rec.Model, rec.Effort = "native", AuthorFamily(a.Cfg, ""), model, effort
	url := fmt.Sprintf("https://github.com/%s/pull/%d", rec.Repo, pr)
	// <PR> in the slash command means the PR URL, so the skill can find it.
	vars := map[string]string{"model": model, "effort": effort, "PR": url, "N": fmt.Sprint(pr), "repo": rec.Repo, "url": url}
	slash := shipit.Fill(nat.Command, vars)
	if slash == "" {
		slash = fmt.Sprintf("/code-review %s %s", effort, url)
	}
	vars["PR"] = fmt.Sprint(pr)
	prompt := slash + "\n\nWhen the review is done, end your answer with one JSON object on its own, in exactly this shape:\n" + verdictSpec + "\nAn empty concerns list with verdict approve means you found nothing.\n"
	cmd := runner.Shell(shipit.FillShell(nat.Run, vars))
	cmd.Dir, cmd.Stdin, cmd.Timeout = a.Root, prompt, nat.Timeout.D()
	ch, v := runOne(ctx, a, cmd, dir, "native-0.txt")
	ch.Bytes = len(prompt)
	rec.Chunks = []Chunk{ch}
	rec.Attempts = []Attempt{{Provider: "native", Family: rec.Family, Outcome: ch.Status}}
	if ch.Status != "ok" {
		rec.Status = Failed
		return fmt.Errorf("native review: %s: %s", ch.Status, ch.Error)
	}
	rec.Status, rec.Verdict, rec.Concerns = Done, v.Verdict, v.Concerns
	return nil
}

// runOne runs one prompt and parses its verdict; the raw output is kept.
func runOne(ctx context.Context, a *app.App, cmd runner.Cmd, dir, rawName string) (Chunk, Verdict) {
	start := a.Now()
	res, err := a.R.Run(ctx, cmd)
	ch := Chunk{Exit: res.Exit, Seconds: a.Now().Sub(start).Seconds()}
	rawPath := filepath.Join(dir, "review-raw", rawName)
	if werr := state.WriteFile(rawPath, []byte(res.Stdout+"\n--- stderr ---\n"+res.Stderr)); werr == nil {
		ch.Raw, _ = filepath.Rel(dir, rawPath)
	}
	switch {
	case err != nil:
		ch.Status, ch.Error = "failed", err.Error()
		return ch, Verdict{}
	case res.TimedOut:
		ch.Status, ch.Error = "timeout", fmt.Sprintf("no answer within %s", cmd.Timeout)
		return ch, Verdict{}
	case res.Exit != 0:
		ch.Status, ch.Error = "failed", runner.Head(strings.TrimSpace(res.Stderr+" "+res.Stdout), 2)
		return ch, Verdict{}
	}
	v, perr := ParseVerdict(res.Stdout)
	if perr != nil {
		ch.Status, ch.Error = "unparsed", perr.Error()
		return ch, Verdict{}
	}
	ch.Status, ch.Verdict, ch.Concerns = "ok", v.Verdict, len(v.Concerns)
	return ch, v
}

func runSecond(ctx context.Context, a *app.App, pr int, dir string, rec *Record, o Options) error {
	sec := a.Cfg.Review.Second
	author := AuthorFamily(a.Cfg, o.Author)
	pick := providers.Choose(sec.Providers, author, a.LookPath)
	cands := pick.Usable()
	if o.Provider != "" {
		var only []providers.Candidate
		for _, c := range pick.Order {
			if c.Name == o.Provider {
				if !c.Usable {
					rec.Status = Blocked
					rec.Attempts = append(rec.Attempts, Attempt{Provider: c.Name, Family: c.Family, Outcome: c.Reason})
					return fmt.Errorf("provider %s cannot review: %s", c.Name, c.Reason)
				}
				only = append(only, c)
			}
		}
		if len(only) == 0 {
			rec.Status = Blocked
			return fmt.Errorf("no provider named %q in review.second.providers", o.Provider)
		}
		cands = only
	}
	for _, c := range pick.Order {
		if !c.Usable {
			rec.Attempts = append(rec.Attempts, Attempt{Provider: c.Name, Family: c.Family, Outcome: "skipped: " + c.Reason})
		}
	}
	if len(cands) == 0 {
		rec.Status = Blocked
		return fmt.Errorf("no second-review provider is usable for author family %s; see attempts", author)
	}
	diff, err := a.GH.Diff(ctx, pr)
	if err != nil {
		return err
	}
	for _, c := range cands {
		p := c.Provider
		rec.Provider, rec.Family, rec.Host, rec.Skill, rec.Chunks = p.Name, c.Family, p.Host, "", nil
		if c.Via == "skill" {
			rec.Status, rec.Skill = NeedsSkill, p.Skill
			rec.Attempts = append(rec.Attempts, Attempt{Provider: p.Name, Family: c.Family, Outcome: "needs-skill " + p.Skill})
			return nil
		}
		if why := overQuota(a, p, len(Split(diff, promptBudget(p)))); why != "" {
			rec.Attempts = append(rec.Attempts, Attempt{Provider: p.Name, Family: c.Family, Outcome: "skipped: " + why})
			continue
		}
		chunks, v, outcome := runProvider(ctx, a, pr, dir, rec.Repo, author, p, diff, sec.Parallel)
		rec.Attempts = append(rec.Attempts, Attempt{Provider: p.Name, Family: c.Family, Outcome: outcome})
		rec.Chunks = chunks
		if outcome == "ok" {
			rec.Status, rec.Verdict, rec.Concerns = Done, v.Verdict, v.Concerns
			return nil
		}
	}
	rec.Status, rec.Provider, rec.Family, rec.Host = Blocked, "", "", ""
	return fmt.Errorf("every usable second-review provider failed; see attempts")
}

func promptBudget(p shipit.Provider) int {
	kb := p.MaxPromptKB
	if kb <= 0 {
		kb = 20
	}
	return kb*1024 - len(promptHead(0, 0, 0, "", "")) - 64
}

func promptHead(i, n, pr int, repo, author string) string {
	return fmt.Sprintf(`You are reviewing part %d of %d of pull request #%d in %s, written by a model from the %s family.
Look for correctness bugs, security problems and broken behaviour in this diff only. Ignore style.
Reply with JSON only, no prose, in exactly this shape:
%s
An empty concerns list with verdict "approve" means you found nothing.

<diff>
`, i, n, pr, repo, author, verdictSpec)
}

func runProvider(ctx context.Context, a *app.App, pr int, dir, repo, author string, p shipit.Provider, diff string, parallel int) ([]Chunk, Verdict, string) {
	parts := Split(diff, promptBudget(p))
	if p.Parallel > 0 {
		parallel = p.Parallel
	}
	if parallel <= 0 {
		parallel = 1
	}
	chunks := make([]Chunk, len(parts))
	verdicts := make([]Verdict, len(parts))
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for i, part := range parts {
		wg.Add(1)
		go func(i int, part Part) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			prompt := promptHead(i+1, len(parts), pr, repo, author) + part.Text + "</diff>\n"
			var cmd runner.Cmd
			if p.Host != "" {
				// providers.Choose refuses a host provider with no command (ssh
				// would start a login shell and run the diff) or a dashed host.
				cmd = runner.Cmd{Name: "ssh", Args: []string{p.Host, p.Command}}
			} else {
				cmd = runner.Shell(p.Command)
			}
			cmd.Dir, cmd.Stdin, cmd.Timeout = a.Root, prompt, p.Timeout.D()
			ch, v := runOne(ctx, a, cmd, dir, fmt.Sprintf("%s-%d.txt", safeFile(p.Name), i+1))
			ch.Index, ch.Files, ch.Bytes = i+1, part.Files, len(prompt)
			chunks[i], verdicts[i] = ch, v
		}(i, part)
	}
	wg.Wait()
	noteCalls(a, p, len(parts))
	agg := Verdict{Verdict: "approve", Concerns: []Concern{}}
	for i, ch := range chunks {
		if ch.Status != "ok" {
			return chunks, Verdict{}, fmt.Sprintf("part %d %s: %s", ch.Index, ch.Status, ch.Error)
		}
		if verdicts[i].Verdict != "approve" {
			agg.Verdict = "changes"
		}
		agg.Concerns = append(agg.Concerns, verdicts[i].Concerns...)
	}
	return chunks, agg, "ok"
}

// calls are kept per provider in <root>/.gship/calls/<name>.jsonl so
// max_calls_per_hour holds across runs and sub-agents.
func callsPath(a *app.App, name string) string {
	return filepath.Join(a.Root, ".gship", "calls", safeFile(name)+".jsonl")
}

// safeFile turns a provider name into a file name that cannot leave its
// folder (providers.Choose already refuses unsafe names; this is the
// backstop for Ingest's --provider).
func safeFile(name string) string {
	if shipit.SafeName(name) {
		return name
	}
	b := []byte(name)
	for i, c := range b {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
		if !ok {
			b[i] = '_'
		}
	}
	return "x" + string(b)
}

func overQuota(a *app.App, p shipit.Provider, need int) string {
	if p.MaxCallsPerHour <= 0 {
		return ""
	}
	b, err := os.ReadFile(callsPath(a, p.Name)) // #nosec G304 -- gship's own state
	if err != nil {
		return ""
	}
	cut := a.Now().Add(-time.Hour)
	used := 0
	for _, l := range strings.Split(string(b), "\n") {
		var e struct {
			At time.Time `json:"at"`
			N  int       `json:"n"`
		}
		if json.Unmarshal([]byte(l), &e) == nil && e.At.After(cut) {
			used += e.N
		}
	}
	if used+need > p.MaxCallsPerHour {
		return fmt.Sprintf("rate limit: %d calls in the last hour + %d needed > max_calls_per_hour %d", used, need, p.MaxCallsPerHour)
	}
	return ""
}

func noteCalls(a *app.App, p shipit.Provider, n int) {
	line, _ := json.Marshal(map[string]any{"at": a.Now().UTC(), "n": n})
	_ = state.AppendLine(callsPath(a, p.Name), line)
}

// Ingest records the output of a review run outside gship (a skill
// provider): each file is one part's raw output. author is the family that
// wrote the code (the --author flag; "" means review.native.family).
func Ingest(ctx context.Context, a *app.App, pr int, dir, stage, provider, family, author string, files []string) (*Record, error) {
	if stage != Native && stage != Second {
		return nil, fmt.Errorf("--stage must be native or second, got %q", stage)
	}
	if len(files) == 0 {
		return nil, errors.New("ingest needs at least one output file")
	}
	fam := shipit.NormFamily(family)
	if stage == Second && fam == "" {
		return nil, errors.New("a second review needs its provider's family")
	}
	if stage == Second && fam == AuthorFamily(a.Cfg, author) {
		return nil, fmt.Errorf("provider %s is in the author's family %s; a second review cannot come from it", provider, family)
	}
	rec := &Record{PR: pr, Stage: stage, Provider: provider, Family: fam, StartedAt: a.Now().UTC(), Concerns: []Concern{}, Verdict: "approve", SHA: HeadSHA(ctx, a, pr)}
	if stage == Native {
		rec.Family = AuthorFamily(a.Cfg, author)
		rec.Model, rec.Effort = nativeModel(a.Cfg)
	}
	for i, f := range files {
		b, err := os.ReadFile(f) // #nosec G304 -- a file the agent names
		if err != nil {
			return nil, err
		}
		raw := filepath.Join(dir, "review-raw", fmt.Sprintf("%s-ingest-%d.txt", safeFile(provider), i+1))
		if err := state.WriteFile(raw, b); err != nil {
			return nil, err
		}
		v, err := ParseVerdict(string(b))
		ch := Chunk{Index: i + 1, Bytes: len(b), Status: "ok"}
		ch.Raw, _ = filepath.Rel(dir, raw)
		if err != nil {
			ch.Status, ch.Error = "unparsed", err.Error()
			rec.Chunks = append(rec.Chunks, ch)
			rec.Status = Failed
			_ = Save(dir, rec, a.Cfg)
			return rec, fmt.Errorf("%s: %w", f, err)
		}
		ch.Verdict, ch.Concerns = v.Verdict, len(v.Concerns)
		if v.Verdict != "approve" {
			rec.Verdict = "changes"
		}
		rec.Concerns = append(rec.Concerns, v.Concerns...)
		rec.Chunks = append(rec.Chunks, ch)
	}
	rec.Status = Done
	end := a.Now().UTC()
	rec.EndedAt = &end
	return rec, Save(dir, rec, a.Cfg)
}

// Triage records what the agent did with the concerns. Every concern is
// either fixed or rejected, and a rejection needs a note saying why. It
// also records the PR head now: the fixes are part of what was reviewed and
// triaged, and the reviews gate compares this SHA with the head it merges.
// Re-running it after a clean rebase re-records the head.
func Triage(ctx context.Context, a *app.App, pr int, dir, stage string, fixed, rejected int, note string) (*Record, error) {
	if stage != Native && stage != Second {
		return nil, fmt.Errorf("--stage must be native or second, got %q", stage)
	}
	rec, err := Load(dir, stage)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, fmt.Errorf("no %s review recorded; run it first", stage)
	}
	if rec.Status != Done && rec.Status != Triaged {
		return nil, fmt.Errorf("%s review is %s; only a finished review can be triaged", stage, rec.Status)
	}
	if fixed < 0 || rejected < 0 || fixed+rejected != len(rec.Concerns) {
		return nil, fmt.Errorf("fixed (%d) + rejected (%d) must equal the %d concerns recorded", fixed, rejected, len(rec.Concerns))
	}
	if rejected > 0 && strings.TrimSpace(note) == "" {
		return nil, errors.New("a rejected concern needs --note saying why")
	}
	rec.Status, rec.Fixed, rec.Rejected, rec.Note = Triaged, fixed, rejected, note
	rec.TriagedSHA = HeadSHA(ctx, a, pr)
	return rec, Save(dir, rec, a.Cfg)
}

// ErrNotWaivable is returned for an attempt to skip the native review.
var ErrNotWaivable = errors.New("the native review cannot be skipped: no PR merges unreviewed by its builder")

// Skip records a per-PR skip of the second review that the user asked for.
func Skip(a *app.App, pr int, dir, stage, reason, by string) (*Record, error) {
	if stage != Second {
		return nil, ErrNotWaivable
	}
	if strings.TrimSpace(reason) == "" || strings.TrimSpace(by) == "" {
		return nil, errors.New("a skip needs --reason and --by-user (who asked, in their words)")
	}
	now := a.Now().UTC()
	rec := &Record{PR: pr, Stage: stage, Status: Skipped, SkipReason: reason, SkippedBy: by, StartedAt: now, EndedAt: &now, Concerns: []Concern{}}
	return rec, Save(dir, rec, a.Cfg)
}

// ReviewedSHA is the head the record vouches for: the triage's when there
// is one, else the review's.
func (r *Record) ReviewedSHA() string {
	if r.TriagedSHA != "" {
		return r.TriagedSHA
	}
	return r.SHA
}

func short(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

// BodyLine is the line for the PR body, so a review or a skip is never silent.
func BodyLine(r *Record, cfg *shipit.Config) string {
	if r == nil {
		return ""
	}
	who := r.Provider
	if r.Stage == Native {
		who = fmt.Sprintf("%s (%s, %s)", familyName(r.Family), r.Model, r.Effort)
	} else if r.Family != "" {
		who = fmt.Sprintf("%s (%s)", r.Provider, r.Family)
	}
	switch r.Status {
	case Skipped:
		return fmt.Sprintf("%s review skipped at the user's request (%s): %s", r.Stage, r.SkippedBy, r.SkipReason)
	case Running:
		return fmt.Sprintf("%s review running", r.Stage)
	case NeedsSkill:
		return fmt.Sprintf("%s review by %s pending: run skill %s, then gship review ingest", r.Stage, who, r.Skill)
	case Failed, Blocked:
		return fmt.Sprintf("%s review %s", r.Stage, r.Status)
	}
	line := fmt.Sprintf("%s review by %s", r.Stage, who)
	if sha := r.ReviewedSHA(); sha != "" {
		line += " at " + short(sha)
	}
	line += fmt.Sprintf(": %d concerns", len(r.Concerns))
	if r.Status == Triaged {
		line += fmt.Sprintf(", %d fixed, %d rejected", r.Fixed, r.Rejected)
		if r.Note != "" {
			line += ": " + r.Note
		}
	}
	return line
}

func familyName(f string) string {
	if f == "anthropic" {
		return "claude"
	}
	return f
}

// PolicyLine is the PR body line when the second review is not run by policy.
func PolicyLine(cfg *shipit.Config) string {
	switch cfg.Review.Second.Mode {
	case "off":
		return "second review skipped by policy: " + cfg.Review.Second.Reason
	case "optional":
		return "second review skipped (optional, no provider answered): " + cfg.Review.Second.Reason
	}
	return ""
}

// GateResult is the reviews gate's verdict.
type GateResult struct {
	OK    bool     `json:"ok"`
	Lines []string `json:"lines"`
}

// Gate evaluates the reviews gate from the two records. head is the PR's
// head commit now; each review must vouch for it (its own SHA, or the SHA
// its triage recorded). An empty head skips that check (review status,
// when gh cannot say); the land gate always passes one.
func Gate(cfg *shipit.Config, native, second *Record, author, head string) GateResult {
	var g GateResult
	nOK, nLine := stageOK(native, Native, head)
	g.Lines = append(g.Lines, nLine)
	sOK := true
	switch {
	case second != nil && second.Status == Skipped:
		g.Lines = append(g.Lines, BodyLine(second, cfg))
	case cfg.Review.Second.Mode == "off":
		g.Lines = append(g.Lines, PolicyLine(cfg))
	case cfg.Review.Second.Mode == "optional" && second != nil && second.Status == Blocked:
		// optional: run it when a provider answers; when none did, the
		// skip is recorded, never silent.
		g.Lines = append(g.Lines, "ok   "+PolicyLine(cfg))
	default:
		var sLine string
		sOK, sLine = stageOK(second, Second, head)
		g.Lines = append(g.Lines, sLine)
		af := AuthorFamily(cfg, author)
		if second != nil && second.Status != Skipped {
			sf := shipit.NormFamily(second.Family)
			switch {
			case sf == "":
				sOK = false
				g.Lines = append(g.Lines, "FAIL second review names no model family")
			case sf == af || (native != nil && sf == shipit.NormFamily(native.Family)):
				sOK = false
				g.Lines = append(g.Lines, fmt.Sprintf("FAIL second review family %s is the author's family", second.Family))
			}
		}
	}
	g.OK = nOK && sOK
	return g
}

func stageOK(r *Record, stage, head string) (bool, string) {
	if r == nil {
		return false, fmt.Sprintf("FAIL no %s review recorded (gship review run <PR> --stage %s)", stage, stage)
	}
	line := BodyLine(r, nil)
	switch r.Status {
	case Triaged:
	case Done:
		if len(r.Concerns) > 0 {
			return false, fmt.Sprintf("FAIL %s; not triaged (gship review triage <PR> --stage %s --fixed N --rejected M --note …)", line, stage)
		}
		if r.Verdict != "" && r.Verdict != "approve" {
			return false, fmt.Sprintf("FAIL %s; verdict %s with no concern listed: read the raw output, then gship review triage <PR> --stage %s --fixed 0 --rejected 0", line, r.Verdict, stage)
		}
	default:
		return false, "FAIL " + line
	}
	if head != "" {
		sha := r.ReviewedSHA()
		switch {
		case sha == "":
			return false, fmt.Sprintf("FAIL %s; no reviewed commit recorded (re-run gship review triage <PR> --stage %s at the head)", line, stage)
		case sha != head:
			return false, fmt.Sprintf("FAIL %s; head is now %s: review the delta, or if it is only a clean rebase or the triage fixes, re-record with gship review triage <PR> --stage %s", line, short(head), stage)
		}
	}
	return true, "ok   " + line
}

// MarkFailed records that a background run never started.
func MarkFailed(a *app.App, pr int, dir, stage, note string) error {
	now := a.Now().UTC()
	rec := &Record{PR: pr, Stage: stage, Status: Failed, StartedAt: now, EndedAt: &now, Note: note, Concerns: []Concern{}}
	return Save(dir, rec, a.Cfg)
}
