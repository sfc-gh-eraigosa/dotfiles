package updexec

import (
	"context"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/updplan"
)

// Status is a step's (or the synthesized restore step's) outcome.
type Status string

const (
	OK        Status = "ok"
	Failed    Status = "failed"
	Skipped   Status = "skipped"
	DepFailed Status = "dependency-failed"
	// Cancelled is a step the operator stopped (RunHostCtx's context ended)
	// mid-attempt, or one that never started because of it.
	Cancelled Status = "cancelled"
)

// Result is one step's outcome on one host.
type Result struct {
	Step     string
	Kind     updplan.Kind
	Status   Status
	Exit     int // 0 ok; -1 unknown; 255 = ssh transport failure
	Duration time.Duration
	Reason   string
	Notes    []string // remote lines prefixed "fleet: ", prefix stripped
	// Warnings are a workstation step's "WARNING: " lines, prefix stripped.
	Warnings []string
	// OnWorkstation: it ran on this machine, so its exit code is its script's own
	// and never one of the codes fleet's preamble defines.
	OnWorkstation bool
	Attempts      int
	// MaxAttempts is the retry budget Attempts is measured against — set at
	// every return point of runWithRetry (and the synthesized restore's
	// fixed 3-attempt policy in runRestore), so a report line can show
	// "attempt 2/3" without cmd guessing the budget from an id suffix.
	MaxAttempts int
	TimedOut    bool
	// NeedsTerminal is set true whenever this step's failure was caused by
	// ErrNoTerminal — a typed marker HostReport.NeedsTerminal() consults,
	// rather than string-matching Reason. runGhAuth rewrites Reason to the
	// human-readable "needs a terminal" for a login that could not run,
	// which used to also be the ONLY signal NeedsTerminal() had: the string
	// mismatch meant a gh-auth login needing a tty under the Background lane
	// was never routed to the interactive queue.
	NeedsTerminal bool
}

// HostReport is one host's run of the whole plan.
type HostReport struct {
	Host    string
	Plan    string
	Started time.Time
	Results []Result
	Output  string
}

// Failed reports whether any step on this host did not finish ok.
func (h HostReport) Failed() bool {
	for _, r := range h.Results {
		if r.Status != OK {
			return true
		}
	}
	return false
}

// Err returns nil, or an error naming the first non-ok step and its reason.
func (h HostReport) Err() error {
	for _, r := range h.Results {
		if r.Status != OK {
			return fmt.Errorf("step %s: %s", r.Step, r.Reason)
		}
	}
	return nil
}

// Cancelled reports whether the operator cancelled this run.
func (h HostReport) Cancelled() bool {
	for _, r := range h.Results {
		if r.Status == Cancelled {
			return true
		}
	}
	return false
}

// NeedsTerminal reports whether this run stopped on a step that needed a
// terminal the lane it ran under could not provide (ErrNoTerminal) — the
// TUI's Background lane routes such a host to its interactive queue instead
// of marking the row failed.
func (h HostReport) NeedsTerminal() bool {
	for _, r := range h.Results {
		if r.Status == Failed && r.NeedsTerminal {
			return true
		}
	}
	return false
}

// ErrNoTerminal is returned by a StepIO lane (Background) that cannot hand
// the terminal to an interactive step.
var ErrNoTerminal = errors.New("updexec: step needs a terminal this lane cannot provide")

// ErrTransport marks an ssh-level transport failure (exit 255, or a local
// connect/dial failure), distinct from the remote command's own exit code.
var ErrTransport = errors.New("updexec: ssh transport failure")

// StepIO is the lane a step's script is sent over: batch (non-interactive,
// output captured) or interactive (terminal handed to the remote command).
type StepIO interface {
	Batch(ctx context.Context, host string, st updplan.Step, script string) (out string, err error)
	Interactive(ctx context.Context, host string, st updplan.Step, script string) error
}

// Console is the CLI StepIO lane: Batch streams over runner.RunStreamCtx and
// hands every line to Line (if set); Interactive hands the terminal to
// runner.RunInteractive. Preamble and Stdin are consulted ONLY for
// updplan.KindRun steps — a sync or gh-auth script is never prefixed with a
// sudo preamble, and never receives the operator's answers on stdin.
type Console struct {
	R    runner.Runner
	Line func(host, line string)
	// ErrLine receives the remote's STDERR when the runner can separate the
	// streams (runner.SplitStreamer). Nil — the CLI's case — routes stderr to
	// Line instead, which is byte for byte the behaviour before the split.
	ErrLine  func(host, line string)
	Stdin    func(st updplan.Step) string
	Preamble func(st updplan.Step) string
}

// emit routes one line to the callback that owns its stream.
func (c Console) emit(host string, l runner.Line) {
	if l.Stderr && c.ErrLine != nil {
		c.ErrLine(host, l.Text)
		return
	}
	if c.Line != nil {
		c.Line(host, l.Text)
	}
}

// runScript prepends Preamble's text to script VERBATIM — no separator is
// added here. Preamble is a complete statement list: every producer
// (bgPreamble, localAnswerPreamble) is responsible for ending its own text
// with "; " or "&& " so the concatenation is valid shell. This used to join
// with " && " unconditionally, which broke every producer that already
// terminated its own text with "; " (bgPreamble's sudoGate guard, its
// exported-answers prefix) — the result was "... || exit 92;  && cd ...", a
// syntax error on EVERY TUI background run step.
func (c Console) runScript(st updplan.Step, script string) string {
	if st.Kind != updplan.KindRun || c.Preamble == nil || st.OnWorkstation() {
		return script
	}
	return c.Preamble(st) + script
}

func (c Console) runStdin(st updplan.Step) string {
	if st.Kind != updplan.KindRun || c.Stdin == nil || st.OnWorkstation() {
		return ""
	}
	return c.Stdin(st)
}

// Batch streams script over runner.RunStreamCtx, forwarding every line to
// Line (if set) and collecting them into the returned output. An ssh exit
// of 255 is mapped to ErrTransport (wrapped so errors.Is still finds it and
// exitCode can still recover 255). exec.ErrWaitDelay on its own (i.e. NOT
// joined with a real *exec.ExitError) means the child's own command
// finished successfully and only the output-draining goroutine was still
// running when WaitDelay elapsed — that is runner plumbing, not a failure
// of the remote command, so it is treated as success.
func (c Console) Batch(ctx context.Context, host string, st updplan.Step, script string) (string, error) {
	var out []string
	var err error

	if st.OnWorkstation() {
		w, ok := c.R.(workstationRunner)
		if !ok {
			return "", fmt.Errorf("step %s runs on the workstation, which this runner cannot do", st.ID)
		}
		c.R = w.OnWorkstation()
		script = "export FLEET_HOST=" + ShQuote(host) + "; " + script
	}

	// Prefer the split capability so stderr can be told from progress; a
	// runner without it (every pre-existing test double) streams merged, and
	// every line is stdout — exactly the behaviour before the split.
	if ss, ok := c.R.(runner.SplitStreamer); ok {
		lines, done := ss.RunSplitStreamCtx(ctx, host, c.runStdin(st), c.runScript(st, script))
		for l := range lines {
			c.emit(host, l)
			out = append(out, l.Text)
		}
		err = <-done
	} else {
		lines, done := c.R.RunStreamCtx(ctx, host, c.runStdin(st), c.runScript(st, script))
		for l := range lines {
			c.emit(host, runner.Line{Text: l})
			out = append(out, l)
		}
		err = <-done
	}

	if errors.Is(err, exec.ErrWaitDelay) && !isExitError(err) {
		err = nil
	}
	if rawExitCode(err) == 255 && !st.OnWorkstation() { // here 255 is the script's own
		err = fmt.Errorf("%w: %v", ErrTransport, err)
	}
	return strings.Join(out, "\n"), err
}

// workstationRunner is an OPTIONAL capability of a runner.Runner: one that can
// run a command on the machine fleet runs on, whatever host it is given. A
// runner without it fails a workstation step; the script never goes to the host.
type workstationRunner interface {
	OnWorkstation() runner.Runner
}

// workstationTurn is held by a workstation step while it runs. The TUI updates
// hosts at once, and their workstation steps share one machine and often one
// checkout. It covers this process's workstation steps and nothing else.
var workstationTurn = make(chan struct{}, 1)

// localLane is an OPTIONAL capability of a StepIO lane: is host this machine?
type localLane interface{ sameMachine(host string) bool }

func (c Console) sameMachine(host string) bool {
	m, ok := c.R.(interface{ SameMachine(string) bool })
	return ok && m.SameMachine(host)
}

// takeTurn waits until no other host's workstation step runs, outside the step's
// own timeout. Only a cancel ends the wait early. The operator is told, through
// the lane when it can, as a silent row looks hung.
func (e Executor) takeTurn(w LineWriter, id string) (done func(), err error) {
	if !e.turn {
		return func() {}, nil
	}
	done = func() { <-workstationTurn }
	select {
	case workstationTurn <- struct{}{}:
		return done, nil
	default:
	}
	msg := fmt.Sprintf("fleet: step %s is waiting for another host's step on this machine", id)
	if c, ok := e.IO.(interface{ emit(string, runner.Line) }); ok {
		c.emit(e.turnHost, runner.Line{Text: msg})
	} else {
		w.Line(msg)
	}
	select {
	case workstationTurn <- struct{}{}:
		return done, nil
	case <-e.ctx().Done():
		return nil, e.ctx().Err()
	}
}

// interactiveCtxRunner is an OPTIONAL capability of a runner.Runner: one
// that can run an interactive command under a context deadline and actually
// kill the remote child when it lapses, rather than merely abandoning it.
// It is not part of runner.Runner itself — adding a method there would
// ripple into every other package's Runner test double — so Console type-
// asserts for it instead.
type interactiveCtxRunner interface {
	RunInteractiveCtx(ctx context.Context, host string, argv ...string) error
}

// Interactive hands the terminal to the runner, preferring
// interactiveCtxRunner whenever the runner implements it — it enforces
// ctx's deadline (if any) by actually killing the child (RunInteractiveCtx,
// built on exec.CommandContext), rather than merely abandoning it. A
// context with no deadline behaves identically either way: an
// exec.CommandContext built from an undeadlined ctx never cancels, so
// preferring the capability costs nothing when there is no deadline to
// enforce.
//
// If the runner does NOT implement interactiveCtxRunner, Interactive runs
// UNBOUNDED — it never races a goroutine calling RunInteractive against a
// bare time.After: on expiry that used to return context.DeadlineExceeded
// to the caller while the goroutine — and the `ssh -t` child it owns —
// kept running, holding the terminal and the clone open for RunHost's
// restore steps to collide with. A real terminal session hitting this path
// with a runner that lacks the capability is rare, and an honest "ran to
// completion" beats a dishonest "timed out" that leaves the child alive.
//
// The capability is used with no deadline too: ctx is also how a cancel (Ctrl-C,
// SIGTERM) reaches the child.
func (c Console) Interactive(ctx context.Context, host string, st updplan.Step, script string) error {
	script = c.runScript(st, script)
	if icr, ok := c.R.(interactiveCtxRunner); ok {
		return icr.RunInteractiveCtx(ctx, host, script)
	}
	return c.R.RunInteractive(host, script)
}

// Background is the TUI StepIO lane: Batch is identical to Console's.
// Interactive is where it differs — but NOT unconditionally. A run step
// marked interactive: true (the shipped default plan's install.sh) is the
// TUI's unattended-install case: the sudo preamble + stdin credential
// already primed the session, so it is run as Batch, its output still
// flowing to Line/the capture exactly like any other run step. Only a step
// that genuinely needs a human at a keyboard — a gh-auth login, which drives
// a browser device-code flow no preamble can answer — fails with
// ErrNoTerminal, so the executor routes it to the interactive queue instead.
//
// "interactive: true" therefore means "needs a tty ONLY when no unattended
// credential is available", not "always needs a tty" — Console honours the
// plan author's flag literally (there is always a real terminal on that
// lane), and Background narrows it to the one kind of step a background
// session truly cannot service.
type Background struct{ Console }

func (b Background) Interactive(ctx context.Context, host string, st updplan.Step, script string) error {
	if st.Kind == updplan.KindRun {
		_, err := b.Batch(ctx, host, st, script)
		return err
	}
	return ErrNoTerminal
}

// batchLane is an OPTIONAL capability of a StepIO lane: it reports that a
// step the PLAN marks interactive is nonetheless run in BATCH on this lane,
// so its output does reach the capture after all.
//
// It exists because "interactive" is a property of the LANE, not of the plan
// flag alone (see Background above). Without it, runWithRetry wrote
// InteractiveNote into every TUI capture of the default plan's install.sh —
// a step Background captures in full — and histindex then reported those
// fully-observed runs as "not captured", which is exactly the inversion the
// note was added to prevent.
type batchLane interface {
	runsAsBatch(kind updplan.Kind) bool
}

// runsAsBatch mirrors Interactive above: a run step is batched (and captured),
// anything else needs a real terminal.
func (Background) runsAsBatch(kind updplan.Kind) bool { return kind == updplan.KindRun }

// teeable is an optional capability of a StepIO lane: one that can return a
// copy of itself whose Batch/Interactive output ALSO reaches an extra
// callback, without disturbing whatever Line callback it already had.
// Executor.RunHost uses it to tee every lane's remote output into the
// host's capture (Output/LineWriter) automatically — a caller (cmd, the
// TUI) no longer has to remember to wire that itself, which is how a
// headless `fleet update` run's capture used to contain only the step
// banners and never the remote command's own output (e.g. git's `fatal:`
// text reached neither the terminal nor the log).
type teeable interface {
	withLines(out, err func(host, line string)) StepIO
}

// InteractiveNote is written into a capture in place of an interactive
// step's output, which fleet never sees — see runWithRetry.
//
// EXPORTED because a reader has to be able to tell "this run had no
// problems" from "this run's output went somewhere I cannot read". Reporting
// the second as the first is how a host that was never actually observed
// comes to look verified.
const InteractiveNote = "(interactive step: output went to the terminal and is not captured here)"

// StderrMark prefixes a stderr line in a host's captured log. Without it a
// post-mortem of a headless run cannot tell a warning from progress — the
// distinction exists on the wire now, and throwing it away at the capture is
// where it would be lost for good.
//
// It is EXPORTED because the reader (internal/histindex, behind `fleet
// history`) has to strip exactly what this writes. Two copies of "!! " in
// two packages is a silent drift waiting to happen: change one and the
// history view starts showing the mark as literal text while still calling
// the line stdout.
const StderrMark = "!! "

// withLines returns a copy of c whose callbacks ALSO invoke out/err, after
// whatever callbacks c already had.
func (c Console) withLines(out, err func(host, line string)) StepIO {
	origOut, origErr := c.Line, c.ErrLine
	c.Line = func(host, line string) {
		if origOut != nil {
			origOut(host, line)
		}
		out(host, line)
	}
	c.ErrLine = func(host, line string) {
		// Route to the ORIGINAL ErrLine when the caller had one; otherwise the
		// caller wanted stderr on Line (the nil rule) and must keep getting it.
		// Setting ErrLine here would otherwise silently change what a caller
		// with ErrLine == nil sees.
		if origErr != nil {
			origErr(host, line)
		} else if origOut != nil {
			origOut(host, line)
		}
		err(host, line)
	}
	return c
}

// withLines on Background rewires its embedded Console the same way, while
// keeping Background's own Interactive override.
func (b Background) withLines(out, err func(host, line string)) StepIO {
	b.Console = b.Console.withLines(out, err).(Console)
	return b
}

// Output opens a per-host log; LineWriter receives every captured line.
type Output interface {
	Open(host, header string) (LineWriter, string)
}

// LineWriter receives lines for one host's capture.
type LineWriter interface {
	Line(string)
	Close(footer string)
}

// Discard is an Output that keeps nothing — the default when Executor.Out
// is nil.
type Discard struct{}

func (Discard) Open(string, string) (LineWriter, string) { return discardWriter{}, "" }

type discardWriter struct{}

func (discardWriter) Line(string)  {}
func (discardWriter) Close(string) {}

// Executor walks a Plan's steps on one host, applying retries, cascade, and
// the local-changes/restore policy.
type Executor struct {
	IO  StepIO
	Out Output

	Now   func() time.Time    // nil -> time.Now
	Sleep func(time.Duration) // nil -> time.Sleep (backoff)
	Rand  func() float64      // nil -> math/rand (jitter)

	Local updplan.Local // "" = per-repo policy; else overrides every repo (--local / --force)

	NoRestore, Reset, NoRetry bool

	// LeaveCutOff skips restores after a cancel that cut off a script on a remote
	// host: only the ssh ended, and the script may still be using the clone.
	LeaveCutOff bool
	Timeout     time.Duration // >0 overrides every batch step (--timeout)

	// Transport names how a host is reached when that is worth recording:
	// "local" when fleet runs the steps in place because the host is the
	// machine it is running on. Nil or "" is ssh, and the header says nothing.
	Transport func(host string) string

	// runCtx is RunHostCtx's context, carried on the value receiver so every
	// step, retry and backoff of that one run sees it. Unexported: a caller
	// cancels through RunHostCtx, never by building an Executor around one.
	runCtx   context.Context
	here     bool // the host is this machine; asked once, as a laptop's addresses change
	turn     bool // each attempt takes workstationTurn
	turnHost string
	cutOff   bool // see LeaveCutOff
}

func (e Executor) ctx() context.Context {
	if e.runCtx != nil {
		return e.runCtx
	}
	return context.Background()
}

func (e Executor) out() Output {
	if e.Out != nil {
		return e.Out
	}
	return Discard{}
}

func (e Executor) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// sleep waits out a retry backoff, returning early when the run is
// cancelled: a two-minute backoff must not hold a cancelled host hostage.
func (e Executor) sleep(d time.Duration) {
	if d <= 0 {
		return
	}
	if e.Sleep != nil {
		e.Sleep(d)
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-e.ctx().Done():
	}
}

func (e Executor) modeLabel() string {
	if e.Reset {
		return "FORCE RESET"
	}
	return "fast-forward"
}

// effectiveTimeout resolves a step's per-attempt deadline: an interactive
// step only ever gets a deadline the plan set explicitly (Executor.Timeout
// never touches it); a batch step's deadline is Executor.Timeout when set,
// else the step's own (already-defaulted) Timeout.
func (e Executor) effectiveTimeout(st updplan.Step) time.Duration {
	if st.Interactive {
		return st.Timeout
	}
	if e.Timeout > 0 {
		return e.Timeout
	}
	return st.Timeout
}

// RunHost walks p's steps, in Order(), against host.
func (e Executor) RunHost(host string, p updplan.Plan) HostReport {
	return e.RunHostCtx(context.Background(), host, p)
}

// RunHostCtx is RunHost under ctx. Cancelling ctx kills the step in flight
// (its local ssh, exactly as a timeout does), skips its retries, and marks it
// and every step not yet started Cancelled. A due restore still runs, on a
// context the cancel does not reach: stopping an update must not strand the
// operator's stashed work or leave the clone on the target branch.
func (e Executor) RunHostCtx(ctx context.Context, host string, p updplan.Plan) HostReport {
	e.runCtx = ctx
	if l, ok := e.IO.(localLane); ok {
		e.here = l.sameMachine(host)
	}
	started := e.now()
	via := ""
	if e.Transport != nil {
		if t := e.Transport(host); t != "" {
			via = " via=" + t
		}
	}
	header := fmt.Sprintf("fleet update — host=%s plan=%s mode=%s%s started=%s",
		host, p.Source, e.modeLabel(), via, started.Format(time.RFC3339))
	w, path := e.out().Open(host, header)
	// Tee every batch line the lane produces into w, in addition to whatever
	// Line callback the caller already set (cmd echoes to stdout; the TUI
	// feeds its log pane). Without this, a caller that never wires its own
	// Line into the capture gets a log containing only the step banners.
	if t, ok := e.IO.(teeable); ok {
		e.IO = t.withLines(
			func(_, line string) { w.Line(line) },
			// The prefix is applied unconditionally: RunHost has a value
			// receiver, so its rewired e.IO never escapes this call and there
			// is no path that tees twice.
			func(_, line string) { w.Line(StderrMark + line) },
		)
	}

	rep := HostReport{Host: host, Plan: p.Source, Started: started, Output: path}
	status := map[string]Status{}
	pending := map[string]*restoreInfo{}

	for _, st := range p.Order() {
		if ctx.Err() != nil {
			res := Result{Step: st.ID, Kind: st.Kind, Status: Cancelled, Reason: "cancelled"}
			status[st.ID] = res.Status
			rep.Results = append(rep.Results, res)
			e.fireDueRestores(w, host, p, pending, st.ID, &rep)
			continue
		}
		if blocker := e.firstStopBlocker(st, status, p); blocker != "" {
			res := Result{Step: st.ID, Kind: st.Kind, Status: DepFailed, Reason: "blocked by " + blocker}
			status[st.ID] = res.Status
			rep.Results = append(rep.Results, res)
			e.noteOutcome(w, host, res)
			e.fireDueRestores(w, host, p, pending, st.ID, &rep)
			continue
		}

		res := e.runStepWithRetry(w, host, st, p)
		if res.Status == Failed && ctx.Err() != nil {
			// A step that failed because the cancel killed it (an
			// interactive gh login, say) was cancelled, not failed.
			res.Status, res.Reason = Cancelled, "cancelled"
		}
		if res.Status == Cancelled {
			e.cutOff = e.LeaveCutOff && st.Kind == updplan.KindRun && !st.OnWorkstation() && !e.here
		}
		status[st.ID] = res.Status
		rep.Results = append(rep.Results, res)
		e.noteOutcome(w, host, res)

		if st.Kind == updplan.KindSync {
			e.armAndMaybeRestoreNow(w, host, p, st, res, pending, &rep)
		}
		e.fireDueRestores(w, host, p, pending, st.ID, &rep)
	}

	// Key the footer off the report, not ctx: a cancel that lands after the
	// last step finished stopped nothing, and the capture must agree with
	// the row (HostReport.Cancelled is what the TUI renders).
	if rep.Cancelled() {
		w.Close("cancelled")
		return rep
	}
	w.Close("finished")
	return rep
}

// stderrEmitter is a StepIO that can carry a line fleet itself writes down
// the SAME stderr path the remote's stderr takes. After RunHostCtx tees it,
// that one call reaches every consumer: the caller's stderr (the TUI's
// errors pane and live badge) or its Line when it has none (the CLI's
// terminal), and the capture with StderrMark (`fleet history`). Writing to
// the capture alone would let the live badge and history disagree about the
// same run.
type stderrEmitter interface {
	emitStderr(host, line string) bool
}

// emitStderr sends line through ErrLine. It reports false when ErrLine is
// unset (an IO RunHostCtx never teed), so the caller can fall back.
func (c Console) emitStderr(host, line string) bool {
	if c.ErrLine == nil {
		return false
	}
	c.ErrLine(host, line)
	return true
}

// noteOutcome writes a step's outcome when it did not succeed, so the run
// log says what happened. Without it a sync skipped on a dirty clone left
// only "state=dirty branch=main" in the log: every later step was silently
// absent, and the run read as finished with no warnings.
//
//   - Skipped and Failed (a main step or a restore) go to stderr, so the
//     live badge and `fleet history` both count them, through one
//     classifier (histindex.WarnFilter).
//   - DependencyFailed is the cascade of a failure already counted above, so
//     it is written to the capture as a plain line: one dirty clone badges
//     the run once, not once per blocked step.
//   - OK and Cancelled write nothing (a cancel changes the capture's footer).
func (e Executor) noteOutcome(w LineWriter, host string, res Result) {
	line := fmt.Sprintf("fleet: step %s %s", res.Step, res.Status)
	if res.Reason != "" {
		line += ": " + res.Reason
	}
	switch res.Status {
	case Skipped, Failed:
		e.warn(w, host, line)
	case DepFailed:
		w.Line(line)
	}
}

func (e Executor) warn(w LineWriter, host, line string) {
	if em, ok := e.IO.(stderrEmitter); ok && em.emitStderr(host, line) {
		return
	}
	w.Line(StderrMark + line)
}

// firstStopBlocker returns the id of the first need whose own status is not
// OK and whose own on_failure is "stop" (or is itself dependency-failed),
// or "" if st is not blocked. Siblings whose need failed under
// on_failure: continue are NOT blocked by that need.
func (e Executor) firstStopBlocker(st updplan.Step, status map[string]Status, p updplan.Plan) string {
	for _, need := range st.Needs {
		ns, seen := status[need]
		if !seen || ns == OK {
			continue
		}
		if ns == DepFailed {
			return need
		}
		needStep, ok := p.Step(need)
		if ok && needStep.OnFailure == updplan.OnFailureStop {
			return need
		}
	}
	return ""
}

// restoreInfo tracks what a repo's sync step recorded about the branch it
// was on before syncing, so a synthesized "<repo>.restore" step can put it
// back.
type restoreInfo struct {
	orig  string
	now   string // the branch/SHA the sync step actually landed on, if it switched
	sha   string
	armed bool
}

func (e Executor) armAndMaybeRestoreNow(w LineWriter, host string, p updplan.Plan, st updplan.Step, res Result, pending map[string]*restoreInfo, rep *HostReport) {
	repo, ok := p.RepoOf(st)
	if !ok {
		return
	}
	pi := pending[repo.Name]
	if pi == nil {
		pi = &restoreInfo{}
	}
	switched := false
	for _, n := range res.Notes {
		// Only the FIRST "orig=" note wins: with runWithRetry now
		// accumulating notes across every retried attempt (see its
		// comment), a sync step retried after an early attempt already
		// stashed/switched will emit a SECOND "orig=" note on the
		// successful attempt — reporting the branch that attempt started
		// from, which is already the target branch, not the operator's
		// original one. Overwriting pi.orig with that later note would
		// point the eventual restore at the wrong branch.
		if v, ok := strings.CutPrefix(n, "orig="); ok && pi.orig == "" {
			pi.orig = v
		}
		if strings.HasPrefix(n, "carried stash=") {
			for _, f := range strings.Fields(n) {
				if v, ok := strings.CutPrefix(f, "stash="); ok {
					pi.sha = v
				}
				if v, ok := strings.CutPrefix(f, "from="); ok && pi.orig == "" {
					pi.orig = v
				}
			}
		}
		if v, ok := strings.CutPrefix(n, "switched "); ok {
			switched = true
			if _, now, found := strings.Cut(v, " -> "); found {
				pi.now = now
			}
		}
	}
	if pi.sha != "" || switched {
		pi.armed = true
	}
	if !pi.armed {
		return
	}
	pending[repo.Name] = pi

	if res.Status == Failed {
		if e.restoreDisabled(repo) {
			e.noteRestoreDisabled(rep, st.ID, pi)
		} else {
			rres := e.runRestore(w, host, repo, pi)
			rep.Results = append(rep.Results, rres)
			e.noteOutcome(w, host, rres)
		}
		delete(pending, repo.Name)
	}
}

// restoreDisabled reports whether repo's restore is turned off, either
// globally (--no-restore) or per-repo (restore: false).
func (e Executor) restoreDisabled(repo updplan.Repo) bool {
	return e.NoRestore || !repo.Restore
}

// noteRestoreDisabled records, on the sync step's OWN Result, that a restore
// was armed but never sent — rather than synthesizing a separate
// "<repo>.restore" Result. A synthesized restore Result always carries a
// non-ok Status, and HostReport.Failed() treats any non-ok Result as a host
// failure: an operator who deliberately disabled restore would see every
// otherwise-successful run reported as a failed host.
func (e Executor) noteRestoreDisabled(rep *HostReport, stepID string, pi *restoreInfo) {
	note := "restore disabled"
	if pi.sha != "" {
		branch := pi.now
		if branch == "" {
			branch = pi.orig
		}
		note = fmt.Sprintf("restore disabled; stash=%s kept on %s", pi.sha, branch)
	}
	for i := range rep.Results {
		if rep.Results[i].Step == stepID {
			rep.Results[i].Notes = append(rep.Results[i].Notes, note)
			return
		}
	}
}

// fireDueRestores runs the synthesized restore for every pending repo whose
// LastStepUsing is exactly stepID, regardless of that step's own outcome —
// a restore must still land even when an unrelated later step failed. When
// restore is disabled, NO "<repo>.restore" Result is synthesized at all (see
// noteRestoreDisabled) — the fact is recorded as a note on the step that
// last used the repo instead.
func (e Executor) fireDueRestores(w LineWriter, host string, p updplan.Plan, pending map[string]*restoreInfo, stepID string, rep *HostReport) {
	for name, pi := range pending {
		last, ok := p.LastStepUsing(name, e.here)
		if !ok || last != stepID {
			continue
		}
		repo := p.Repos[name]
		if e.restoreDisabled(repo) {
			e.noteRestoreDisabled(rep, stepID, pi)
		} else if e.cutOff {
			if pi.armed {
				e.warn(w, host, e.leftAsIs(host, repo, pi))
			}
		} else {
			rres := e.runRestore(w, host, repo, pi)
			rep.Results = append(rep.Results, rres)
			e.noteOutcome(w, host, rres)
		}
		delete(pending, name)
	}
}

// leftAsIs tells the operator how to put a repo back by hand.
func (e Executor) leftAsIs(host string, repo updplan.Repo, pi *restoreInfo) string {
	line := fmt.Sprintf("fleet: %s: left %s as it is, because the script that was cut off may still be using it. Once it has ended, run there: git checkout %s", host, repo.Path, pi.orig)
	if pi.sha != "" {
		line += " && git stash apply " + pi.sha
	}
	return line
}

// runRestore runs the synthesized "<repo>.restore" step under its FIXED
// retry policy (3 attempts, retried only on a transport failure, 5m
// per-attempt timeout) — never affected by Executor.NoRetry or Timeout.
func (e Executor) runRestore(w LineWriter, host string, repo updplan.Repo, pi *restoreInfo) Result {
	e.runCtx = context.WithoutCancel(e.ctx()) // cleanup outlives a cancel (see RunHostCtx)
	id := repo.Name + ".restore"
	call := func(ctx context.Context) (string, error) {
		script, err := RestoreScript(repo, pi.orig, pi.sha)
		if err != nil {
			return "", err
		}
		st := updplan.Step{ID: id, Kind: updplan.KindSync}
		return e.IO.Batch(ctx, host, st, script)
	}
	fixed := updplan.Retry{
		Attempts: 3,
		On:       []updplan.RetryOn{updplan.RetryOnTransport},
		Backoff:  updplan.Default().Defaults.Retry.Backoff,
	}
	res := e.runWithRetry(w, id, updplan.KindSync, false, fixed, 5*time.Minute, false,
		updplan.Expect{Exit: []int{0}}, call)
	return res
}

// LabeledScript is one script Executor.RunHost might send for a step,
// labelled for a human reader (printDryRun's output). A script whose
// sending depends on live remote state Scripts cannot observe (e.g. a
// clone, sent only when the precheck reports the repo missing) has
// Optional set.
type LabeledScript struct {
	Label    string
	Script   string
	Optional bool
}

// Scripts returns every script Executor.RunHost might send for st, in the
// same order and built with the SAME builder calls runSync/runRun/
// runGhAuth use — a caller (printDryRun) that only wants to know what WOULD
// be sent no longer re-implements the per-kind script selection logic
// separately from the live path, which is how printDryRun and runSync
// previously drifted (printDryRun showed a clone unconditionally whenever a
// repo had a url, independent of e.Local/e.Reset). It is pure: it shares
// e's Local/Reset overrides, but never touches a network, so a caller
// cannot learn from it whether a sync step's precheck would actually
// report the repo missing or dirty — that is exactly why the
// state-dependent entries are marked Optional rather than omitted or
// asserted unconditionally.
func (e Executor) Scripts(p updplan.Plan, st updplan.Step) ([]LabeledScript, error) {
	switch st.Kind {
	case updplan.KindSync:
		repo, ok := p.RepoOf(st)
		if !ok {
			return nil, fmt.Errorf("updexec: step %q: unknown repo %q", st.ID, st.Repo)
		}
		local := repo.Local
		if e.Local != "" {
			local = e.Local
		}
		var out []LabeledScript
		pc, err := PrecheckScript(repo)
		if err != nil {
			return nil, err
		}
		out = append(out, LabeledScript{Label: "precheck", Script: pc})
		if repo.URL != "" {
			cs, err := CloneScript(repo)
			if err != nil {
				return nil, err
			}
			out = append(out, LabeledScript{Label: "clone (if missing)", Script: cs, Optional: true})
		}
		if local == updplan.LocalRescue {
			rs, err := RescueScript(repo)
			if err != nil {
				return nil, err
			}
			out = append(out, LabeledScript{Label: "rescue (if dirty)", Script: rs, Optional: true})
		}
		ss, err := SyncScript(repo, local, e.Reset)
		if err != nil {
			return nil, err
		}
		out = append(out, LabeledScript{Label: fmt.Sprintf("sync (local=%s)", local), Script: ss})
		return out, nil

	case updplan.KindRun:
		var repoPtr *updplan.Repo
		if repo, ok := p.RepoOf(st); ok {
			repoPtr = &repo
		}
		rs, err := RunScript(st, repoPtr)
		if err != nil {
			return nil, err
		}
		label := "run"
		if st.Interactive {
			label = "run (interactive)"
		}
		if st.OnWorkstation() {
			label = "run (on this machine, FLEET_HOST=<host>)"
		}
		return []LabeledScript{{Label: label, Script: rs}}, nil

	case updplan.KindGhAuth:
		cs, err := GhAuthCheck(st.Hostname)
		if err != nil {
			return nil, err
		}
		ls, err := GhAuthLogin(st.Hostname)
		if err != nil {
			return nil, err
		}
		return []LabeledScript{
			{Label: "check", Script: cs},
			{Label: "login (if check fails, interactive)", Script: ls, Optional: true},
		}, nil

	default:
		return nil, fmt.Errorf("updexec: step %q: unknown kind %q", st.ID, st.Kind)
	}
}

// runStepWithRetry dispatches a plan step to its kind-specific handler.
func (e Executor) runStepWithRetry(w LineWriter, host string, st updplan.Step, p updplan.Plan) Result {
	e.turn, e.turnHost = st.OnWorkstation(), host
	switch st.Kind {
	case updplan.KindSync:
		return e.runSync(w, host, st, p)
	case updplan.KindRun:
		return e.runRun(w, host, st, p)
	case updplan.KindGhAuth:
		return e.runGhAuth(w, host, st)
	default:
		return Result{Step: st.ID, Kind: st.Kind, Status: Failed, Reason: fmt.Sprintf("unknown step kind %q", st.Kind)}
	}
}

func (e Executor) runRun(w LineWriter, host string, st updplan.Step, p updplan.Plan) Result {
	var repoPtr *updplan.Repo
	if repo, ok := p.RepoOf(st); ok {
		repoPtr = &repo
	}
	call := func(ctx context.Context) (string, error) {
		script, err := RunScript(st, repoPtr)
		if err != nil {
			return "", err
		}
		if st.Interactive {
			return "", e.IO.Interactive(ctx, host, st, script)
		}
		return e.IO.Batch(ctx, host, st, script)
	}
	var warnings []string // every attempt's, like Notes
	res := e.runWithRetry(w, st.ID, st.Kind, st.Interactive, st.Retry, e.effectiveTimeout(st), e.NoRetry, st.Expect, func(ctx context.Context) (string, error) {
		out, err := call(ctx)
		if st.OnWorkstation() {
			warnings = append(warnings, linesWithPrefix(out, "WARNING: ")...)
		}
		return out, err
	})
	res.Warnings, res.OnWorkstation = warnings, st.OnWorkstation()
	return res
}

// errSkip marks a sync outcome that is neither ok nor a failure: the step
// is recorded Skipped, with no retry and no cascade beyond the ordinary
// dependency rules.
type errSkip struct{ reason string }

func (s errSkip) Error() string { return s.reason }

// reasonDirtySkip is spec F3's exact skip reason for a dirty clone under
// local: skip.
const reasonDirtySkip = "clone is dirty; re-run with --force to preserve local work in a rescue worktree"

func (e Executor) runSync(w LineWriter, host string, st updplan.Step, p updplan.Plan) Result {
	repo, ok := p.RepoOf(st)
	if !ok {
		return Result{Step: st.ID, Kind: st.Kind, Status: Failed, Reason: fmt.Sprintf("unknown repo %q", st.Repo)}
	}
	local := repo.Local
	if e.Local != "" {
		local = e.Local
	}
	if e.Reset && local == updplan.LocalCarry {
		return Result{Step: st.ID, Kind: st.Kind, Status: Failed, Reason: "--reset is incompatible with local: carry"}
	}

	call := func(ctx context.Context) (string, error) {
		pcScript, err := PrecheckScript(repo)
		if err != nil {
			return "", err
		}
		pcOut, err := e.IO.Batch(ctx, host, st, pcScript)
		if err != nil {
			return pcOut, err
		}
		state, _ := parsePrecheck(pcOut)
		switch state {
		case "missing":
			if repo.URL == "" {
				return pcOut, fmt.Errorf("updexec: repo %q: missing and no url configured", repo.Name)
			}
			cs, err := CloneScript(repo)
			if err != nil {
				return "", err
			}
			return e.IO.Batch(ctx, host, st, cs)
		case "in-progress":
			return pcOut, errSkip{"merge or rebase in progress"}
		case "dirty":
			switch local {
			case updplan.LocalSkip:
				return pcOut, errSkip{reasonDirtySkip}
			case updplan.LocalRescue:
				rs, err := RescueScript(repo)
				if err != nil {
					return "", err
				}
				if _, err := e.IO.Batch(ctx, host, st, rs); err != nil {
					return "", err
				}
				ss, err := SyncScript(repo, local, e.Reset)
				if err != nil {
					return "", err
				}
				return e.IO.Batch(ctx, host, st, ss)
			case updplan.LocalCarry:
				ss, err := SyncScript(repo, local, e.Reset)
				if err != nil {
					return "", err
				}
				return e.IO.Batch(ctx, host, st, ss)
			default:
				return pcOut, fmt.Errorf("updexec: repo %q: invalid local policy %q", repo.Name, local)
			}
		case "clean":
			ss, err := SyncScript(repo, local, e.Reset)
			if err != nil {
				return "", err
			}
			return e.IO.Batch(ctx, host, st, ss)
		default:
			return pcOut, fmt.Errorf("updexec: repo %q: unexpected precheck output %q", repo.Name, pcOut)
		}
	}

	return e.runWithRetry(w, st.ID, st.Kind, false, st.Retry, e.effectiveTimeout(st), e.NoRetry, st.Expect, call)
}

func (e Executor) runGhAuth(w LineWriter, host string, st updplan.Step) Result {
	start := e.now()
	checkOnce := func(ctx context.Context) (string, error) {
		script, err := GhAuthCheck(st.Hostname)
		if err != nil {
			return "", err
		}
		return e.IO.Batch(ctx, host, st, script)
	}

	res := e.runWithRetry(w, st.ID, st.Kind, false, st.Retry, e.effectiveTimeout(st), e.NoRetry, st.Expect, checkOnce)
	if res.Status == OK || res.Status == Cancelled {
		return res
	}
	if res.Exit == 127 {
		res.Reason = "gh not installed"
		return res
	}

	loginScript, err := GhAuthLogin(st.Hostname)
	if err != nil {
		return Result{Step: st.ID, Kind: st.Kind, Status: Failed, Reason: err.Error(),
			Duration: e.now().Sub(start), Attempts: res.Attempts, MaxAttempts: res.MaxAttempts}
	}
	if err := e.IO.Interactive(e.ctx(), host, st, loginScript); err != nil {
		reason := err.Error()
		needsTerminal := errors.Is(err, ErrNoTerminal)
		if needsTerminal {
			reason = "needs a terminal"
		}
		return Result{Step: st.ID, Kind: st.Kind, Status: Failed, Reason: reason,
			Duration: e.now().Sub(start), Attempts: res.Attempts, MaxAttempts: res.MaxAttempts,
			NeedsTerminal: needsTerminal}
	}

	out, err2 := checkOnce(e.ctx())
	exit := exitCode(err2)
	notes := parseNotes(out)
	if err2 == nil && containsInt(st.Expect.Exit, exit) {
		return Result{Step: st.ID, Kind: st.Kind, Status: OK, Exit: exit,
			Duration: e.now().Sub(start), Attempts: res.Attempts + 1, MaxAttempts: res.MaxAttempts, Notes: notes}
	}
	return Result{Step: st.ID, Kind: st.Kind, Status: Failed, Exit: exit,
		Reason: reasonFor(err2, false, exit, 0), Duration: e.now().Sub(start),
		Attempts: res.Attempts + 1, MaxAttempts: res.MaxAttempts, Notes: notes}
}

// handsOverTerminal reports whether this step's output really is going
// somewhere this process cannot see — the only condition under which a
// capture should admit a gap.
//
// The plan's interactive flag alone is NOT that condition: Background runs an
// interactive run step as Batch and tees every line into the capture, so
// keying the note off the flag stamped "output went to the terminal" onto
// captures that hold the whole run, and made histindex report them
// unobserved.
func (e Executor) handsOverTerminal(kind updplan.Kind, interactive bool) bool {
	if !interactive {
		return false
	}
	if b, ok := e.IO.(batchLane); ok && b.runsAsBatch(kind) {
		return false
	}
	return true
}

// runWithRetry runs call under Executor's clock/sleep/rand, retrying per
// retry when the failure class matches, up to a bounded number of
// attempts, each under its own per-attempt deadline.
func (e Executor) runWithRetry(
	w LineWriter, id string, kind updplan.Kind, interactive bool,
	retry updplan.Retry, timeout time.Duration, noRetry bool,
	expect updplan.Expect, call func(context.Context) (string, error),
) Result {
	maxAttempts := retry.Attempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	if noRetry || interactive {
		maxAttempts = 1
	}

	start := e.now()
	var wait time.Duration
	var out string
	var callErr error
	var timedOut bool
	attempts := 0
	// allNotes accumulates every attempt's "fleet: " lines, in order, across
	// retries — not just the last attempt's. A sync step's carry prologue
	// (stash push, branch switch) runs on EVERY attempt, so a stash pushed
	// or a branch switched on an early attempt that then hits a transport
	// failure must still be visible to armAndMaybeRestoreNow once a later
	// attempt succeeds; keeping only the final attempt's notes silently
	// strands that stash with no restore ever armed.
	var allNotes []string

	for n := 1; n <= maxAttempts; n++ {
		if e.ctx().Err() != nil {
			// Cancelled before (or between) attempts: nothing is sent, and
			// no banner claims an attempt that never ran.
			break
		}
		attempts = n
		header := fmt.Sprintf("=== step %s (%s)", id, kind)
		if maxAttempts > 1 {
			header += fmt.Sprintf(" attempt %d/%d", n, maxAttempts)
		}
		if n > 1 && wait > 0 {
			header += fmt.Sprintf(" (after %s)", wait)
		}
		header += " ==="
		w.Line(header)
		if e.handsOverTerminal(kind, interactive) {
			// An interactive step hands the terminal to the remote command
			// (ssh -t), so not one byte of its output passes through this
			// process and none of it can reach the capture. Saying so is the
			// difference between a log that is INCOMPLETE and one that looks
			// like the step did nothing: a two-minute ./install.sh leaves the
			// same empty banner as a no-op, and `fleet history` cannot tell
			// the reader which it was unless the file admits the gap itself.
			w.Line(InteractiveNote)
		}

		done, err := e.takeTurn(w, id)
		if err != nil {
			callErr = err
			break
		}
		ctx := e.ctx()
		var cancel context.CancelFunc
		if timeout > 0 {
			ctx, cancel = context.WithTimeout(ctx, timeout)
		}
		out, callErr = call(ctx)
		done()
		if cancel != nil {
			cancel()
		}
		// A successful attempt is never "timed out", regardless of whether
		// its deadline happened to lapse during Batch's output-drain window
		// after the remote command had already finished (ssh exit 0): only
		// a call that actually FAILED, and did so via the context deadline,
		// counts. Deriving timedOut from ctx.Err() unconditionally used to
		// report a step that finished successfully as a timeout, which
		// could trigger a spurious re-execution under retry.on: [timeout|any].
		timedOut = callErr != nil && timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded)

		allNotes = append(allNotes, parseNotes(out)...)

		var sk errSkip
		if errors.As(callErr, &sk) {
			return Result{Step: id, Kind: kind, Status: Skipped, Reason: sk.reason,
				Duration: e.now().Sub(start), Attempts: attempts, MaxAttempts: maxAttempts, Notes: allNotes}
		}

		exit := exitCode(callErr)
		if !timedOut && (callErr == nil || isExitError(callErr) || errors.Is(callErr, ErrTransport)) && containsInt(expect.Exit, exit) {
			return Result{Step: id, Kind: kind, Status: OK, Exit: exit,
				Duration: e.now().Sub(start), Attempts: attempts, MaxAttempts: maxAttempts, Notes: allNotes}
		}

		if e.ctx().Err() != nil {
			break // cancelled mid-attempt: never retried
		}
		class := classify(callErr, timedOut)
		if n == maxAttempts || !matchesRetry(retry.On, class, exit) {
			break
		}
		wait = retry.Backoff.Wait(n, e.rand())
		e.sleep(wait)
	}

	if e.ctx().Err() != nil {
		return Result{Step: id, Kind: kind, Status: Cancelled, Exit: exitCode(callErr),
			Reason: "cancelled", Duration: e.now().Sub(start),
			Attempts: attempts, MaxAttempts: maxAttempts, Notes: allNotes}
	}
	exit := exitCode(callErr)
	notes := allNotes
	reason := reasonFor(callErr, timedOut, exit, timeout)
	// RestoreScript's fallback prints "fleet: restore-failed stash=<sha>
	// branch=<orig>" on any failure — surface it verbatim rather than the
	// generic "exit status N" a bare *exec.ExitError gives, since it is the
	// only place the SHA and branch a kept stash needs are named.
	for _, n := range notes {
		if strings.HasPrefix(n, "restore-failed") {
			reason = n
			break
		}
	}
	return Result{
		Step: id, Kind: kind, Status: Failed, Exit: exit,
		Reason: reason, Duration: e.now().Sub(start),
		Attempts: attempts, MaxAttempts: maxAttempts, TimedOut: timedOut, Notes: notes,
		NeedsTerminal: errors.Is(callErr, ErrNoTerminal),
	}
}

// rand resolves Executor.Rand: a nil Rand must genuinely default to
// math/rand — Backoff.Wait's own nil handling (return 0.5, the midpoint) is
// meant only for tests that want a deterministic schedule, not for
// production, where a nil Rand used to mean "always the midpoint" (i.e. no
// jitter movement at all) despite the field's own doc comment promising
// math/rand.
func (e Executor) rand() func() float64 {
	if e.Rand != nil {
		return e.Rand
	}
	return mrand.Float64
}

// --- output/exit-code plumbing ----------------------------------------------

func rawExitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func isExitError(err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee)
}

// exitCode maps a StepIO error to a step's exit code: nil -> 0; a wrapped
// ErrTransport -> 255; *exec.ExitError -> its code; anything else -> -1
// (unknown).
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, ErrTransport) {
		return 255
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func classify(err error, timedOut bool) string {
	switch {
	case timedOut:
		return "timeout"
	case errors.Is(err, ErrTransport):
		return "transport"
	default:
		return "exit"
	}
}

func matchesRetry(on []updplan.RetryOn, class string, exit int) bool {
	for _, o := range on {
		switch {
		case o == updplan.RetryOnAny:
			return true
		case string(o) == class:
			return true
		case class == "exit" && strings.HasPrefix(string(o), "exit:"):
			if n, err := strconv.Atoi(strings.TrimPrefix(string(o), "exit:")); err == nil && n == exit {
				return true
			}
		}
	}
	return false
}

func reasonFor(err error, timedOut bool, exit int, timeout time.Duration) string {
	switch {
	case timedOut:
		return fmt.Sprintf("timed out after %s", timeout)
	case errors.Is(err, ErrTransport):
		return "transport failure"
	case err != nil:
		return err.Error()
	default:
		return fmt.Sprintf("unexpected exit %d", exit)
	}
}

func containsInt(xs []int, v int) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

// parseNotes extracts every "fleet: " prefixed line from a script's output,
// with the prefix stripped.
func parseNotes(out string) []string { return linesWithPrefix(out, "fleet: ") }

// linesWithPrefix returns out's lines that start with prefix, without it.
func linesWithPrefix(out, prefix string) []string {
	var notes []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, prefix); ok {
			notes = append(notes, v)
		}
	}
	return notes
}

// parsePrecheck extracts "state=" and "branch=" from PrecheckScript's
// output.
func parsePrecheck(out string) (state, branch string) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "state=") {
			continue
		}
		for _, f := range strings.Fields(line) {
			if v, ok := strings.CutPrefix(f, "state="); ok {
				state = v
			}
			if v, ok := strings.CutPrefix(f, "branch="); ok {
				branch = v
			}
		}
		return state, branch
	}
	return "", ""
}
