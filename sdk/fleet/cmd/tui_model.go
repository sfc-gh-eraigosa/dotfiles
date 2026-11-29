package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/drift"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/histindex"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/reach"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/sshconf"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/sshfail"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/updplan"
)

// tuiMode is the explicit interaction mode. Every key event is routed by mode
// (tui_keys.go) — no hidden flag combinations.
type tuiMode int

const (
	modeNormal tuiMode = iota
	modeSearch
	modeAnswers // pre-wave form: sudo password + install.sh prompt answers
	modeConfirm
	modeHelp
)

// answerField is the cursor within the pre-wave answer form.
type answerField int

const (
	fieldSudo answerField = iota
	fieldWindows
	fieldGemini
	fieldWslnet
	fieldReset
	answerFieldCount
)

// updPhase is where a host sits in the update engine.
type updPhase int

const (
	updQueued   updPhase = iota // waiting for a job slot (or the fallback queue)
	updPrecheck                 // running `sudo -n true` to pick a lane
	updRunning                  // update in flight
	updOK
	updFail
	updCancelled // the operator stopped it (ctrl+c, or q while busy)
)

// updState is a host's update status plus the tail of its captured output.
// Background updates capture output instead of showing it (there is no
// terminal to show it on), so a failure must carry its own explanation.
type updState struct {
	phase updPhase
	log   string
}

type searchState struct {
	input     string
	re        *regexp.Regexp
	err       string
	committed bool
}

type viewport struct{ top, height, width int }

// logEntry is one streamed line tagged with the host that produced it, so a
// concurrent wave stays readable when several installs interleave.
type logEntry struct {
	alias, line string
	at          time.Time
	stderr      bool // the remote wrote this to stderr
	// warn is stderr AND not routine chatter. Computed ONCE, here, because
	// View() must stay pure and cheap and this decision is a regexp sweep.
	warn bool
}

// nowFn is the clock for log timestamps, swapped in tests so frames stay
// byte-stable (the package's rule: never time.Now() in render paths).
var nowFn = time.Now

// logCap bounds the buffer: a fleet-wide install emits tens of thousands of
// lines and the pane only ever shows a screenful.
const logCap = 2000

// tuiModel is the whole dashboard as one value: pure data in, pure frame out.
//
// In-flight ownership invariant: a host is in EXACTLY ONE of pending (being
// polled), updating (owned by the update engine), waking (owned by the
// reachability ladder), or resolved. Refresh skips `updating` and `waking`
// hosts; either completion clears its claim and re-polls. No row is ever
// owned by two async paths at once.
type tuiModel struct {
	// localPowerSave names THIS machine's Wi-Fi interface when its power save
	// is on ("" = none). A seam so tests never fork iw.
	localPowerSave func() string
	rows           []Row
	pending        map[string]bool
	cursor         string // ALIAS, not index — survives the worst-first re-sort
	vp             viewport
	mode           tuiMode

	search   searchState
	selected map[string]bool
	vAnchor  *string

	// update engine (background-first)
	updating map[string]updState
	// wslnetFor holds the WSL networking answer per host, bound when a wave
	// starts. The mode is a per-host choice, so it reaches only the hosts of
	// the wave it was given for; a later wave sends skip unless set again.
	wslnetFor map[string]string
	// dotCleared marks hosts whose FINISHED outcome no longer paints the
	// status dot: `r` clears every one, and leaving the selection clears that
	// host's. Without it an outcome outranked the selection for the rest of the
	// session and space toggled an invisible selection. The UPDATE column keeps
	// the outcome text; the next finishUpdate for the host shows its dot again.
	dotCleared map[string]bool

	bgQueue []string
	iaQueue []string
	iaTotal int               // interactive-queue size this wave, for the handoff banner
	streams map[string]stream // in-flight output channels, by alias
	logs    []logEntry        // interleaved, capped ring of streamed lines
	logOpen bool              // `l` toggles the pane; off restores a full-height list
	// hostOpen and errOpen complete the pane set: the host table, the log, and
	// the stderr stream. Session-only, never persisted — the defaults ARE the
	// contract, and a preference file would be a second source of truth for
	// what `fleet tui` looks like on startup.
	hostOpen  bool           // `h`; on by default
	errOpen   bool           // `e`; OFF by default
	focus     pane           // tab cycles the vim keys over the VISIBLE panes
	logFollow bool           // tail the newest line
	logTop    int            // scroll offset when not following
	logColor  map[string]int // alias -> palette slot, by first appearance
	logDir    string         // where per-run install captures are written
	logSearch searchState    // `/` while the log is focused searches log lines
	// The error pane's own navigation state, deliberately parallel to the
	// log's rather than folded into a shared struct: the existing suite reads
	// m.logFollow / m.logTop directly in a dozen places, and rewriting those is
	// a refactor this objective did not ask for. The BEHAVIOUR is shared
	// (streamNav below); only the three fields are duplicated.
	errFollow bool
	errTop    int
	errSearch searchState
	// errCount is len(errEntries()) maintained incrementally: errActive() is
	// consulted from every height query — i.e. on every keystroke and spinner
	// tick — and rebuilding a filtered copy of a 2000-entry ring that often is
	// a render-path cost with no reason to exist.
	errCount int
	// warns counts each host's non-benign stderr lines: the row badge that
	// says "this exited 0 but wrote warnings".
	warns map[string]int
	// warnFilters is ONE histindex.WarnFilter per alias, so a multi-line
	// advisory (gcloud's 3-line self-update nag) folds correctly even while
	// several hosts interleave their output into the same m.logs buffer — a
	// single shared filter would let another host's line land between an
	// advisory's continuation lines and break the fold. Lazily populated the
	// same way m.warns and m.logColor are.
	warnFilters    map[string]*histindex.WarnFilter
	jobs           int // max concurrent background updates
	running        int // slots in use
	updateRef      string
	plan           updplan.Plan                              // loaded ONCE at startup; the model never calls loadPlan itself
	entry          updplan.Entry                             // plan.Entry(), computed once in newTUIModel — the plan never changes after startup
	hasEntry       bool                                      // the plan has a run step to headline
	entrySHA       string                                    // short commit `u` would deliver for the entry repo (resolveEntrySHA); "" = unknown
	file           string                                    // the --file value the plan was loaded from, if any; re-passed to the interactive handoff's self-exec
	repo           string                                    // the --repo value the plan/gff resolution used; re-passed to the interactive handoff's self-exec so a routed host resolves against the SAME checkout
	self           func() (string, error)                    // resolves the executable path for the interactive handoff's self-exec; os.Executable in production, injected in tests
	inHerdr        bool                                      // fleet itself runs in a herdr pane (HERDR_ENV=1): herdr refuses a nested client, so `S` explains instead
	herdrMachines  func(bin string) (map[string]bool, error) // saved herdr machines by ssh target (`herdr machine list --json`); injected in tests
	herdrServerOff func(alias string) (off, known bool)      // asks the host, through the model's runner, whether its herdr server is turned off (herdrServerOffVia); nil = never ask. Injected in tests
	herdrAsking    string                                    // the host `S` is waiting on an answer from ("" = none): a second `S` is ignored until it comes, so one press is one handoff
	herdrBin       func() string                             // resolves the LOCAL herdr client for the `S` attach; empty = not installed here. Injected in tests so the suite does not depend on the build host
	ans            answers                                   // pre-supplied answers for this wave (memory-only credential)
	ansField       answerField                               // cursor in the answer form
	policy         bgPolicy                                  // standing lane policy from gff (bgPolicyFromFlags); the form never edits it

	// reachability ladder — its own ownership set, same invariant as updating
	waking map[string]bool
	wake   waker // nil = --no-wake

	// ansPath is where the non-secret prompt preferences persist. INJECTED,
	// not resolved here: a model that reached os.UserConfigDir() itself made
	// every test write to the developer's real config, which is both a
	// hermeticity bug and a rude thing to do to someone's home directory.
	// Empty (the test default) disables persistence entirely.
	ansPath string

	// ---- history -----------------------------------------------------------
	// History is VIEW state, deliberately NOT a tuiMode. Modes exist to
	// reroute keystrokes (a key typed in search is text, not a motion);
	// history reroutes nothing -- every motion, the pane toggles and the
	// search key mean exactly what they always did. Only what the panes READ
	// changes, from a live stream to a stored capture. Making it a mode would
	// have forced a second copy of the whole normal-mode routing table.
	histOn bool
	// histScope is the hosts the run list covers, snapshotted from
	// updateTargets() when H was pressed -- the same selection-or-cursor rule
	// the update and wake keys use. Snapshotted rather than re-read so that
	// moving the cursor inside the run list cannot silently change which runs
	// it lists.
	histScope []string
	histRuns  []histindex.Summary
	// histCursor is keyed by the run's PATH for the same reason m.cursor is
	// keyed by alias rather than an index: the list is re-sorted and
	// re-loaded, and an index would point at a different row afterwards.
	histCursor string
	// histPath is the capture currently OPEN (empty = the list level), and
	// histLines is its parsed body rendered as stream entries. The live buffer
	// in m.logs is deliberately left alone while this is set: an update that is
	// still running keeps appending to it, so closing the run shows the present
	// again with nothing lost.
	histPath  string
	histLines []logEntry
	// histPending is the run enter asked to open and whose read has not landed
	// yet. The read is async, so its answer is accepted only while this still
	// names it: leaving history clears it, and enter is ignored while it is
	// set. Without that a late answer put a capture back on the dashboard, or
	// a second enter's answer saved the already cleared follow state as the
	// live one.
	histPending string
	// histErrCount mirrors errCount for the opened capture: counted once at
	// open, so the pane's height queries stay off a per-keystroke rebuild.
	histErrCount int
	// histTop is the run list's own scroll offset. m.vp is the HOST list's and
	// clampViewport recomputes it from the host cursor, so slicing the runs by
	// it rendered a header with nothing under it whenever the host cursor sat
	// deeper than the run count.
	histTop int
	// liveFollow / liveErrFollow remember whether the stream panes were
	// following before a capture was opened, so closing it restores them.
	liveFollow    bool
	liveErrFollow bool

	hosts map[string]sshconf.Host
	// local is who THIS machine is, and localAlias is the fleet row that IS
	// it ("" when we are running from a machine outside the fleet). Both are
	// set once via setLocal — injected rather than detected here, so the
	// model stays a pure value and tests never read the real hostname.
	local      localHost
	localAlias string
	run        runner.Runner
	base       Baseliner
	now        time.Time
	spinner    string // frame injected; tests keep it fixed for stable goldens
	// sudoChecked records that the typed credential has been proven against a
	// host, so committing the form twice does not re-ask. Cleared whenever
	// the secret changes.
	sudoChecked bool
	// sudoChecking is true while a verdict is outstanding: the form ignores
	// a second commit rather than firing a second `sudo -S -v` at the host.
	sudoChecking bool
	// sudoCheckSeq numbers each check issued. A verdict carrying an older
	// number belongs to a secret that has since been edited, or to a form
	// the operator backed out of, and is dropped — a stale "accepted" must
	// not prove a password it never saw, and a stale "rejected" must not
	// wipe a retyped one.
	sudoCheckSeq int
	status       string
	quitReq      bool
	// quitting is set by the second q while busy: every update has been
	// cancelled and the dashboard exits as soon as none is left in flight
	// (see Update). A third q exits without waiting.
	quitting bool

	// cancels holds each running background update's cancel func, by alias,
	// from streamStartedMsg until its bgUpdateDoneMsg.
	cancels map[string]context.CancelFunc
	// cancelReq marks a host cancelled while no cancel func exists yet — in
	// precheck, or between pump issuing beginStream and its streamStartedMsg.
	// The arriving message honours it, so no cancel is lost to that window.
	cancelReq map[string]bool
	// cancelArm is what the first ctrl+c offered to cancel; a second ctrl+c
	// cancels exactly these hosts, and any other key disarms it.
	cancelArm []string
}

func newTUIModel(hosts []sshconf.Host, r runner.Runner, base Baseliner, now time.Time, ref string, jobs int, plan updplan.Plan) tuiModel {
	m := tuiModel{
		pending:       map[string]bool{},
		selected:      map[string]bool{},
		updating:      map[string]updState{},
		streams:       map[string]stream{},
		logColor:      map[string]int{},
		logFollow:     true,
		errFollow:     true,
		warns:         map[string]int{},
		warnFilters:   map[string]*histindex.WarnFilter{},
		hostOpen:      true, // the fleet is what the tool is for
		logOpen:       true, // on by default: shipped off, it was undiscoverable
		errOpen:       false,
		focus:         paneHost,
		waking:        map[string]bool{},
		hosts:         map[string]sshconf.Host{},
		jobs:          jobs,
		updateRef:     ref,
		plan:          plan,
		self:          os.Executable,
		herdrBin:      func() string { return localHerdr(exec.LookPath, fileExists, os.Getenv("HOME")) },
		inHerdr:       os.Getenv("HERDR_ENV") == "1",
		herdrMachines: listHerdrMachines,
		herdrServerOff: func(alias string) (bool, bool) {
			return herdrServerOffVia(context.Background(), r, alias, herdrProbeTimeout)
		},
		run:     r,
		base:    base,
		now:     now,
		vp:      viewport{height: 20, width: 100},
		spinner: "⠋",
	}
	m.entry, m.hasEntry = plan.Entry()
	m.localPowerSave = localPowerSaveIface
	for _, h := range hosts {
		m.hosts[h.Alias] = h
		m.pending[h.Alias] = true
		m.rows = append(m.rows, Row{Alias: h.Alias, Class: "polling"})
	}
	sortByAlias(m.rows)
	if len(m.rows) > 0 {
		m.cursor = m.rows[0].Alias
	}
	return m
}

func (m tuiModel) Init() tea.Cmd {
	cmds := make([]tea.Cmd, 0, len(m.rows))
	for _, r := range m.rows {
		cmds = append(cmds, pollHostWake(m.hosts[r.Alias], m.peersFor(r.Alias), m.run, m.base, m.wake))
	}
	return tea.Batch(cmds...)
}

// setLocal records who this machine is and which fleet row, if any, IS it.
//
// The pick walks m.rows, which newTUIModel has already sorted by alias, so a
// config where two blocks both point here (an alias and a loopback tunnel is
// the ordinary way that happens) resolves to the SAME row on every run —
// map iteration order would have moved the highlight between restarts.
func (m *tuiModel) setLocal(me localHost) {
	m.local = me
	m.localAlias = ""
	for _, r := range m.rows {
		if isLocalHost(m.hosts[r.Alias], me) {
			m.localAlias = r.Alias
			return
		}
	}
}

// ---- helpers over the row list -------------------------------------------

func (m tuiModel) indexOf(alias string) int {
	for i, r := range m.rows {
		if r.Alias == alias {
			return i
		}
	}
	return -1
}

func (m *tuiModel) setRow(row Row) {
	for i := range m.rows {
		if m.rows[i].Alias == row.Alias {
			m.rows[i] = row
			return
		}
	}
	m.rows = append(m.rows, row)
}

// resort keeps the cursor on its alias — the whole reason cursor is alias-keyed.
func (m *tuiModel) resort() {
	sortByAlias(m.rows)
	if m.indexOf(m.cursor) < 0 && len(m.rows) > 0 {
		m.cursor = m.rows[0].Alias
	}
	m.clampViewport()
}

// clampViewport enforces vp.top <= indexOf(cursor) < vp.top+height so the
// cursor is always on screen and the header never scrolls away.
func (m *tuiModel) clampViewport() {
	h := m.visibleRows()
	if h < 1 {
		h = 1
	}
	i := m.indexOf(m.cursor)
	if i < 0 {
		m.vp.top = 0
		return
	}
	if i < m.vp.top {
		m.vp.top = i
	}
	if i >= m.vp.top+h {
		m.vp.top = i - h + 1
	}
	max := len(m.rows) - h
	if max < 0 {
		max = 0
	}
	if m.vp.top > max {
		m.vp.top = max
	}
	if m.vp.top < 0 {
		m.vp.top = 0
	}
}

// visibleRows is the terminal height minus the chrome (title, header, status).
// visibleRows is how many host rows fit — which shrinks when the log pane is
// open, so every motion/paging calculation follows the split automatically.
func (m tuiModel) visibleRows() int { return m.listHeight() }

func (m *tuiModel) moveTo(i int) {
	// History is a different VIEW of the same model, so the motion keys move
	// whichever list is on screen. Branching here rather than in the keymap
	// is what keeps j/k/gg/G/ctrl+d/ctrl+f working in both without a second
	// routing table to drift out of sync.
	if m.histOn {
		m.histMoveTo(i)
		return
	}
	if len(m.rows) == 0 {
		return
	}
	if i < 0 {
		i = 0
	}
	if i > len(m.rows)-1 {
		i = len(m.rows) - 1
	}
	m.cursor = m.rows[i].Alias
	m.clampViewport()
}

func (m *tuiModel) move(d int) {
	if m.histOn {
		i := m.histIndexOf(m.histCursor)
		if i < 0 {
			i = 0
		}
		m.histMoveTo(i + d)
		return
	}
	i := m.indexOf(m.cursor)
	if i < 0 {
		i = 0
	}
	m.moveTo(i + d)
}

// ---- search ---------------------------------------------------------------

// rowText is what a search pattern matches against: the rendered line, so
// `/behind` and `/unreachable` work as naturally as `/hostname`.
func (m tuiModel) rowText(r Row) string {
	// Branch is in the haystack on purpose: `/feature` + select-all + `u` is
	// the targeting workflow the branch column exists to enable.
	return strings.Join([]string{r.Alias, r.Commit, branchCell(r), statusLabel(r), r.Note}, " ")
}

// compileSearch applies vim smartcase: case-insensitive unless the pattern
// contains an uppercase letter. An invalid pattern keeps the previous compiled
// regexp so the highlight does not flicker while typing `[a-`.
// compileInto applies vim smartcase to any search state, so the host filter
// and the log search cannot drift apart.
func compileInto(st *searchState) {
	s := st.input
	if s == "" {
		st.re, st.err = nil, ""
		return
	}
	pat := s
	if s == strings.ToLower(s) {
		pat = "(?i)" + s
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		st.err = "bad pattern: " + cleanReErr(err)
		return
	}
	st.re, st.err = re, ""
}

func (m *tuiModel) compileSearch() {
	s := m.search.input
	if s == "" {
		m.search.re, m.search.err = nil, ""
		return
	}
	pat := s
	if s == strings.ToLower(s) {
		pat = "(?i)" + s
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		m.search.err = "bad pattern: " + cleanReErr(err)
		return
	}
	m.search.re, m.search.err = re, ""
}

func cleanReErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 {
		s = s[i+2:]
	}
	return s
}

func (m tuiModel) matches(r Row) bool {
	return m.search.re != nil && m.search.re.MatchString(m.rowText(r))
}

// matchIndexes indexes the ACTIVE list, because moveTo does: in history the
// positions are run rows, and matching host rows there handed a host's
// position to the run cursor.
func (m tuiModel) matchIndexes() []int {
	var out []int
	if m.histOn {
		for i, r := range m.histRuns {
			if m.search.re != nil && m.search.re.MatchString(histRowText(r)) {
				out = append(out, i)
			}
		}
		return out
	}
	for i, r := range m.rows {
		if m.matches(r) {
			out = append(out, i)
		}
	}
	return out
}

// jumpMatch moves to the next (d=1) or previous (d=-1) match, wrapping.
func (m *tuiModel) jumpMatch(d int) {
	idx := m.matchIndexes()
	if len(idx) == 0 {
		m.status = "no matches"
		return
	}
	cur := m.indexOf(m.cursor)
	if m.histOn {
		cur = m.histIndexOf(m.histCursor)
	}
	if d > 0 {
		for _, i := range idx {
			if i > cur {
				m.moveTo(i)
				return
			}
		}
		m.moveTo(idx[0]) // wrap
		return
	}
	for k := len(idx) - 1; k >= 0; k-- {
		if idx[k] < cur {
			m.moveTo(idx[k])
			return
		}
	}
	m.moveTo(idx[len(idx)-1]) // wrap
}

// ---- selection ------------------------------------------------------------

// visualRange is the anchor..cursor span while in visual mode.
func (m tuiModel) visualRange() (int, int, bool) {
	if m.vAnchor == nil {
		return 0, 0, false
	}
	a, b := m.indexOf(*m.vAnchor), m.indexOf(m.cursor)
	if a < 0 || b < 0 {
		return 0, 0, false
	}
	if a > b {
		a, b = b, a
	}
	return a, b, true
}

func (m tuiModel) isSelected(i int) bool {
	if a, b, ok := m.visualRange(); ok && i >= a && i <= b {
		return true
	}
	return m.selected[m.rows[i].Alias]
}

// selectedAliases returns the selection in table order — the order the batch
// confirm strip lists and the queue runs.
func (m tuiModel) selectedAliases() []string {
	var out []string
	for i, r := range m.rows {
		if m.isSelected(i) {
			out = append(out, r.Alias)
		}
	}
	return out
}

// filteredRows is what the operator can currently see through the search: the
// rows an action should apply to. With no active pattern it is every row.
func (m tuiModel) filteredRows() []Row {
	if m.search.re == nil {
		return m.rows
	}
	var out []Row
	for _, r := range m.rows {
		if m.matches(r) {
			out = append(out, r)
		}
	}
	return out
}

// selectAllFiltered selects every visible row, or clears them when they are
// already all selected. A PARTIAL selection is completed rather than toggled
// off, so the key never destroys a selection the operator built by hand.
func (m *tuiModel) selectAllFiltered() {
	rows := m.filteredRows()
	if len(rows) == 0 {
		return
	}
	all := true
	for _, r := range rows {
		if !m.selected[r.Alias] {
			all = false
			break
		}
	}
	for _, r := range rows {
		if all {
			m.deselect(r.Alias)
		} else {
			m.selectHost(r.Alias)
		}
	}
	if all {
		m.status = "selection cleared"
	} else {
		m.status = fmt.Sprintf("%d host(s) selected", len(m.selected))
	}
}

// clearDot stops a finished outcome from painting alias's status dot, so the
// dot reads as selection again.
func (m *tuiModel) clearDot(alias string) {
	if m.dotCleared == nil {
		m.dotCleared = map[string]bool{}
	}
	m.dotCleared[alias] = true
}

// selectHost and deselect are the only ways a host joins or leaves the
// selection, and either one clears the host's finished outcome from its dot:
// a green/red dot is a terminal state (the run itself stays in history), and
// while it showed, the dot could not say whether the host was chosen. A host
// still updating has no outcome yet, so its result shows when it lands.
// Re-selecting a host that is already chosen (a completing `a`, a visual
// range over it) changes nothing, so its outcome dot stays.
func (m *tuiModel) selectHost(alias string) {
	if m.selected[alias] {
		return
	}
	m.selected[alias] = true
	m.clearDot(alias)
}

func (m *tuiModel) deselect(alias string) {
	delete(m.selected, alias)
	m.clearDot(alias)
}

// showSelection is `r`'s state transition: every finished outcome gives its
// dot back to the selection. Hosts still queued or updating have no outcome
// yet, so their result will show when it lands.
func (m *tuiModel) showSelection() {
	for alias, st := range m.updating {
		if st.phase == updOK || st.phase == updFail || st.phase == updCancelled {
			m.clearDot(alias)
		}
	}
}

// updateTargets is the selection, or the cursor row when nothing is selected.
func (m tuiModel) updateTargets() []string {
	if s := m.selectedAliases(); len(s) > 0 {
		return s
	}
	if m.cursor != "" {
		return []string{m.cursor}
	}
	return nil
}

// ---- update engine --------------------------------------------------------

// startUpdate seeds the engine: every target goes to precheck, which routes it
// to the background wave or the interactive fallback.
func (m *tuiModel) startUpdate(targets []string) tea.Cmd {
	// The plan's declared inputs have no form in the TUI yet: a value the
	// host can find for itself (default/default_from) is applied, but one
	// only the operator can answer has nowhere to come from. Refuse here,
	// before a host is contacted, exactly as the headless lane does —
	// running the plan without the value would converge the wrong thing.
	if missing := missingInputs(m.plan, targets, inputValues{}); len(missing) > 0 {
		m.status = fmt.Sprintf("plan needs values the TUI cannot ask for: %s — run `fleet update --input <id>=<value> …` instead", strings.Join(missing, ", "))
		return nil
	}
	var cmds []tea.Cmd
	var busy []string
	var started []string
	for _, a := range targets {
		// Guard on the PHASE, not on presence in the map. A finished host
		// keeps its ok/FAIL entry so the row can still show the outcome, so a
		// presence test meant a host could be updated exactly ONCE per session
		// and every later attempt was skipped in silence.
		if m.inFlight(a) {
			busy = append(busy, a)
			continue
		}
		// Re-running clears the previous outcome, or the row would show a
		// stale "ok" while the new attempt is still deciding.
		m.updating[a] = updState{phase: updPrecheck}
		delete(m.warns, a)       // the badge must describe THIS attempt
		delete(m.warnFilters, a) // a stale advisory from the LAST attempt must not fold this attempt's first real line
		delete(m.pending, a)     // ownership moves to the engine
		delete(m.cancelReq, a)   // a cancel aimed at an earlier attempt must not stop this one
		cmds = append(cmds, precheckSudo(a, m.run))
		started = append(started, a)
	}
	if m.ans.wslnet != "" {
		if m.wslnetFor == nil {
			m.wslnetFor = map[string]string{}
		}
		for _, a := range started {
			m.wslnetFor[a] = m.ans.wslnet
		}
		m.ans.wslnet = ""
	}
	m.iaTotal = 0

	// Say what happened. A double-press used to report "updating 0 host(s)",
	// which reads the same as a successful start and hides the reason.
	switch {
	case len(cmds) == 0 && len(busy) > 0:
		m.status = fmt.Sprintf("already updating %s — left it running", strings.Join(busy, ", "))
	case len(busy) > 0:
		m.status = fmt.Sprintf("updating %d host(s) (plan: %s) (skipped %s: already running)",
			len(cmds), planLabel(m.plan.Source), strings.Join(busy, ", "))
	default:
		m.status = fmt.Sprintf("updating %d host(s) (plan: %s)", len(cmds), planLabel(m.plan.Source))
	}
	return tea.Batch(cmds...)
}

// planLabel is the plan's Source for the status line: "built-in default"
// when the built-in plan carries no path, else the Source itself, elided in
// the MIDDLE so a long value can never push the status line past the
// terminal width (the demo width guard, TestDemoFrames) while still keeping
// both ends readable.
//
// This used to truncate from the FRONT (keep only the tail), which for a
// value like "built-in default (no /very/long/home/path/.config/fleet/
// fleet.yaml)" dropped the "built-in default (no " marker entirely once the
// path was long enough — the status line then named a file that was NOT
// actually loaded. Eliding the middle instead keeps the leading marker (or
// the start of an explicit --file path) AND the trailing filename, and is
// rune-safe: slicing by len(string) (bytes) could split a multi-byte rune.
func planLabel(source string) string {
	if source == "" {
		return "built-in default"
	}
	const max = 40
	r := []rune(source)
	if len(r) <= max {
		return source
	}
	const ellipsis = "…"
	// -1 rune reserved for the ellipsis itself.
	headLen := (max - 1) / 2
	tailLen := (max - 1) - headLen
	return string(r[:headLen]) + ellipsis + string(r[len(r)-tailLen:])
}

// pump fills free job slots from the background queue. When the wave is fully
// hostAnswers is the answer set host a's update runs with: the session's
// answers plus the WSL networking answer bound to a when its wave started
// (consumed here, so a re-run of that host does not resend it).
func (m *tuiModel) hostAnswers(a string) answers {
	ans := m.ans
	ans.wslnet = m.wslnetFor[a]
	delete(m.wslnetFor, a)
	return ans
}

// drained it releases the interactive fallback queue, one host at a time.
func (m *tuiModel) pump() tea.Cmd {
	var cmds []tea.Cmd
	for m.running < m.jobs && len(m.bgQueue) > 0 {
		a := m.bgQueue[0]
		m.bgQueue = m.bgQueue[1:]
		m.updating[a] = updState{phase: updRunning}
		m.running++
		cmds = append(cmds, beginStream(a, m.plan, m.hostAnswers(a), m.policy, m.run, m.logDir))
	}
	// Interactive handoffs need the terminal to themselves, so they only run
	// once no background update can print over them.
	if m.running == 0 && len(m.bgQueue) == 0 && len(m.iaQueue) > 0 {
		a := m.iaQueue[0]
		m.iaQueue = m.iaQueue[1:]
		m.updating[a] = updState{phase: updRunning}
		m.running++
		total := m.iaTotal
		if total == 0 {
			total = len(m.iaQueue) + 1
		}
		pos := total - len(m.iaQueue)
		return tea.Batch(append(cmds, interactiveHandoff(m.self, a, m.file, m.updateRef, m.repo, m.hostAnswers(a), pos, total))...)
	}
	return tea.Batch(cmds...)
}

// finishUpdate records the outcome, releases the slot, and re-polls the host —
// the invariant is "an update completion always refreshes its row".
func (m *tuiModel) finishUpdate(alias, log string, err error) tea.Cmd {
	if m.running > 0 {
		m.running--
	}
	st := updState{phase: updOK, log: log}
	switch {
	case isCancelled(err):
		st = updState{phase: updCancelled, log: log}
	case err != nil:
		st = updState{phase: updFail, log: strings.TrimSpace(log + " " + err.Error())}
	}
	m.updating[alias] = st
	delete(m.dotCleared, alias) // a new outcome is news: the dot shows it again
	cmds := []tea.Cmd{pollHost(m.hosts[alias], m.run, m.base)}
	if c := m.pump(); c != nil {
		cmds = append(cmds, c)
	}
	return tea.Batch(cmds...)
}

// busy reports whether the engine still owns work — used by the quit guard.
func (m tuiModel) busy() bool {
	if m.running > 0 || len(m.bgQueue) > 0 || len(m.iaQueue) > 0 || len(m.waking) > 0 {
		return true
	}
	for _, s := range m.updating {
		if s.phase == updPrecheck || s.phase == updRunning || s.phase == updQueued {
			return true
		}
	}
	return false
}

// inFlight is true while an async path owns this host; refresh must skip it,
// and neither `u` nor `s` may claim it. Wake counts: a ladder that gets its
// row re-polled underneath it produces a verdict for a probe nobody asked for.
// canAuthorize reports whether offering ssh-copy-id on the cursor host would
// help. Only an auth-failed host qualifies: it answered SSH and refused our
// credential, which is exactly what authorizing a key fixes. An unreachable
// host has nothing to authorize against, and a working one needs nothing. A
// host that takes keys only is excluded too: ssh-copy-id would have no
// password to log in with, so that row's tip names `fleet keys enroll`.
func (m tuiModel) canAuthorize() bool {
	if !m.canStartConfigAction() {
		return false
	}
	i := m.indexOf(m.cursor)
	return i >= 0 && m.rows[i].Class == string(drift.AuthFailed) &&
		!sshfail.IsHostKey(m.rows[i].Note) && !sshfail.IsKeysOnly(m.rows[i].Note)
}

// canTrust is canAuthorize's twin for the OTHER auth fault: the host answered
// but its key does not match our known_hosts. That is fixed here, by
// `fleet trust`, not on the host — so it gets its own key (T) rather than
// overloading A, whose ssh-copy-id would be refused by the same check.
func (m tuiModel) canTrust() bool {
	if !m.canStartConfigAction() {
		return false
	}
	i := m.indexOf(m.cursor)
	return i >= 0 && m.rows[i].Class == string(drift.AuthFailed) && sshfail.IsHostKey(m.rows[i].Note)
}

// rowTip is the status-line nudge for the cursor row: what is wrong and which
// key fixes it. The keys otherwise live only in the `?` overlay, which is not
// where anyone looks while staring at a red row. It names a key only when that
// key would act: a host another path owns (polling, waking, updating) gets no
// tip, and a healthy one needs none. `fleet status` prints the CLI side of the
// same advice (bootstrapHint).
func (m tuiModel) rowTip() string {
	i := m.indexOf(m.cursor)
	if i < 0 || !m.canStartConfigAction() {
		return ""
	}
	r := m.rows[i]
	if u, ok := m.updating[r.Alias]; ok && u.phase == updFail {
		return r.Alias + ": last update failed — press H for its history, e for stderr, u to retry"
	}
	switch r.Class {
	case string(drift.AuthFailed):
		if m.canTrust() {
			return fmt.Sprintf("%s: %s — press T to compare fingerprints and trust", r.Alias, r.Note)
		}
		if sshfail.IsKeysOnly(r.Note) {
			return fmt.Sprintf("%s: refuses this machine's key and takes no password — on a machine that already reaches it, run: fleet keys enroll %s", r.Alias, selfDest())
		}
		return r.Alias + ": refused our key — press A to authorize it (ssh-copy-id), or s once if it uses a password"
	case string(drift.Unreachable):
		// The same local cause bootstrapHint names under `fleet status`: a
		// sleeping radio HERE makes live hosts look unreachable, and waking
		// them cannot fix that.
		if m.localPowerSave != nil {
			if iface := m.localPowerSave(); iface != "" {
				return fmt.Sprintf("%s: unreachable — this machine's Wi-Fi (%s) has power_save on, a likely cause (see `fleet status`); w to wake", r.Alias, iface)
			}
		}
		return r.Alias + ": unreachable — press w to wake it"
	case string(drift.Behind):
		return fmt.Sprintf("%s: %s behind — press u to update", r.Alias, plural(r.Behind, "commit"))
	case string(drift.Unknown):
		return r.Alias + ": install state unknown — press u to update"
	case string(drift.Divergent):
		return r.Alias + ": ahead/divergent (check BRANCH) — press u to update"
	}
	// The PINS column is width-gated; when it is hidden, a healthy-looking row
	// must not hide tool drift.
	if r.Pins != nil && r.Pins.Drift > 0 && !m.showPins() {
		n := r.Pins.Drift
		sub := "tools off their"
		if n == 1 {
			sub = "tool off its"
		}
		return fmt.Sprintf("%s: %d %s pin — run `fleet pins status --installed` on it", r.Alias, n, sub)
	}
	return ""
}

// canStartConfigAction reports whether the cursor host is free to act on. A
// host is in exactly one of pending / updating / waking / resolved, and two
// async paths must never own one row.
func (m tuiModel) canStartConfigAction() bool {
	return m.cursor != "" && !m.inFlight(m.cursor) && !m.pending[m.cursor]
}

func (m tuiModel) inFlight(alias string) bool {
	if m.waking[alias] {
		return true
	}
	s, ok := m.updating[alias]
	return ok && (s.phase == updQueued || s.phase == updPrecheck || s.phase == updRunning)
}

// inFlightUpdates lists every host the update engine still owns (queued,
// in precheck, or running), alias-sorted so a status line reads the same
// on every press.
func (m tuiModel) inFlightUpdates() []string {
	var out []string
	for _, r := range m.rows {
		if s, ok := m.updating[r.Alias]; ok && (s.phase == updQueued || s.phase == updPrecheck || s.phase == updRunning) {
			out = append(out, r.Alias)
		}
	}
	return out
}

// cancelTargets is ctrl+c's scope: the in-flight hosts among updateTargets()
// (selection, else cursor) — the same rule `u` uses — and, when none of
// those is in flight, every in-flight update.
func (m tuiModel) cancelTargets() []string {
	all := m.inFlightUpdates()
	in := map[string]bool{}
	for _, a := range all {
		in[a] = true
	}
	var scoped []string
	for _, a := range m.updateTargets() {
		if in[a] {
			scoped = append(scoped, a)
		}
	}
	if len(scoped) > 0 {
		return scoped
	}
	return all
}

// cancelUpdates stops each host's update wherever it is: a queued host leaves
// its queue, a running one has its context cancelled (killing the step's
// local ssh), and one with no cancel func yet is marked so the message that
// brings it honours the cancel. Returns how many it touched.
func (m *tuiModel) cancelUpdates(aliases []string) int {
	n := 0
	for _, a := range aliases {
		s, ok := m.updating[a]
		if !ok {
			continue
		}
		switch s.phase {
		case updQueued:
			m.bgQueue = slices.DeleteFunc(slices.Clone(m.bgQueue), func(v string) bool { return v == a })
			m.iaQueue = slices.DeleteFunc(slices.Clone(m.iaQueue), func(v string) bool { return v == a })
			m.updating[a] = updState{phase: updCancelled}
			delete(m.dotCleared, a) // a new outcome is news (see finishUpdate)
		case updPrecheck, updRunning:
			if c := m.cancels[a]; c != nil {
				c()
			} else {
				if m.cancelReq == nil {
					m.cancelReq = map[string]bool{}
				}
				m.cancelReq[a] = true
			}
		default:
			continue
		}
		n++
	}
	return n
}

// startWake claims each target and runs its ladder in the BACKGROUND lane.
// tea.ExecProcess would suspend the entire dashboard, which is the freeze this
// whole feature exists to remove.
func (m *tuiModel) startWake(targets []string) tea.Cmd {
	var cmds []tea.Cmd
	for _, a := range targets {
		if m.inFlight(a) {
			continue
		}
		m.waking[a] = true
		cmds = append(cmds, wakeHost(m.hosts[a], m.peersFor(a), m.run, m.wakePolicy()))
	}
	if len(cmds) == 0 {
		return nil
	}
	m.status = fmt.Sprintf("waking %d host(s)", len(cmds))
	return tea.Batch(cmds...)
}

// peersFor offers every other fleet host as a relay candidate, marking the
// ones whose rows have already resolved to something other than unreachable —
// relaying through a second sleeping host helps nobody.
func (m tuiModel) peersFor(target string) []reach.Peer {
	out := make([]reach.Peer, 0, len(m.rows))
	for _, r := range m.rows {
		if r.Alias == target {
			continue
		}
		h := m.hosts[r.Alias]
		name := h.HostName
		if name == "" {
			name = r.Alias
		}
		out = append(out, reach.Peer{
			Alias:    r.Alias,
			HostName: name,
			// A host that refused us cannot run a relayed command, so it is
			// no more usable as a hop than an unreachable one.
			Reachable: !m.pending[r.Alias] && r.Class != string(drift.Unreachable) &&
				r.Class != string(drift.AuthFailed) && r.Class != "polling",
		})
	}
	return out
}

// wakePolicy is the model's ladder budget. The TUI always allows the ladder
// when the operator asks for it explicitly with `w`.
func (m tuiModel) wakePolicy() reach.Policy {
	return reach.Policy{Enabled: true, Budget: flagWakeTimeout, Retries: 2}
}

// refresh re-polls every host the update engine does not currently own (F2b).
func (m *tuiModel) refresh() tea.Cmd {
	var cmds []tea.Cmd
	for _, r := range m.rows {
		if m.inFlight(r.Alias) {
			continue
		}
		m.pending[r.Alias] = true
		cmds = append(cmds, pollHostWake(m.hosts[r.Alias], m.peersFor(r.Alias), m.run, m.base, m.wake))
	}
	m.status = fmt.Sprintf("refreshing %d host(s)", len(cmds))
	return tea.Batch(cmds...)
}

// ---- log buffer -----------------------------------------------------------

// appendLog is the stdout form, kept so every existing caller and test reads
// the same as before the streams were split.
func (m *tuiModel) appendLog(alias, line string) { m.appendLogLine(alias, line, false) }

// appendLogLine adds a line tagged by the stream that produced it, and
// enforces the cap. ONE buffer feeds both panes: two buffers would evict at
// different rates and the panes would disagree about what arrived.
func (m *tuiModel) appendLogLine(alias, line string, isErr bool) {
	// Claim a colour slot the first time a host says anything, so the mapping
	// is stable for the session and independent of how the lines interleave.
	if m.logColor == nil {
		m.logColor = map[string]int{}
	}
	if _, ok := m.logColor[alias]; !ok {
		m.logColor[alias] = len(m.logColor)
	}
	if m.warnFilters == nil {
		m.warnFilters = map[string]*histindex.WarnFilter{}
	}
	wf, ok := m.warnFilters[alias]
	if !ok {
		wf = &histindex.WarnFilter{}
		m.warnFilters[alias] = wf
	}
	// Colour stripped BEFORE classifying, exactly as histindex.Read and
	// captureEntries do for the same line read back from the capture — or a
	// colourised advisory/benign line would badge live yet count 0 in history.
	warn := wf.Warn(histindex.Line{Text: ansi.Strip(line), Stderr: isErr})
	if warn {
		if m.warns == nil {
			m.warns = map[string]int{}
		}
		m.warns[alias]++
	}
	m.logs = append(m.logs, logEntry{
		alias: alias, line: line, at: nowFn(), stderr: isErr, warn: warn,
	})
	if warn {
		m.errCount++
	}
	if len(m.logs) > logCap {
		// Dropping from the front keeps the newest output, which is what an
		// operator watching an install wants.
		//
		// logTop and errTop index DIFFERENT slices, so a single eviction shifts
		// them by different amounts: logTop indexes m.logs (every line), while
		// errTop indexes the filtered WARNING view. A dropped line that is not a
		// warning (plain stdout, or benign/advisory stderr) moves logTop but
		// leaves the warning view -- and errTop -- where they were; a dropped
		// WARNING line moves both. Decrementing both by one (the old way)
		// silently walked the error pane's scroll upward each time a progress
		// line aged out.
		drop := len(m.logs) - logCap
		droppedErr := 0
		for _, e := range m.logs[:drop] {
			if e.warn {
				droppedErr++
				m.errCount--
			}
		}
		m.logs = m.logs[drop:]
		// While a run is open the offsets index the CAPTURE, and the live
		// buffer's own offsets are reset when the run closes — so a busy
		// update must not scroll the stored run the operator is reading.
		if m.histRunOpen() {
			return
		}
		if m.logTop >= drop {
			m.logTop -= drop
		} else {
			m.logTop = 0
		}
		if m.errTop >= droppedErr {
			m.errTop -= droppedErr
		} else {
			m.errTop = 0
		}
	}
}

// errEntries is the error pane's projection: the WARNING subset, in order, of
// whichever source is on screen — the opened capture in history, the live
// buffer otherwise. It is NOT every stderr line: routine chatter (git's
// fetch/checkout progress, sudo's prompt echo) and advisory noise (gcloud's
// self-update nag, npm warn, pip's [notice]) are real stderr but never a
// warning, and showing them here is what made the pane disagree with the
// badge — the same line could raise "errors: 3" while the row showed no ⚠ at
// all. tailFor deliberately does NOT follow: a host row's FAIL text is about
// the run that just failed, not about a capture the operator happens to be
// reading.
func (m tuiModel) errEntries() []logEntry {
	out := make([]logEntry, 0, m.errCount)
	for _, e := range m.logEntries() {
		if e.warn {
			out = append(out, e)
		}
	}
	return out
}

// warnTotals is the status bar's summary: lines, and how many hosts wrote
// them. Over an OPENED capture it reports that capture's own figures: m.warns
// is written only by appendLogLine, so the live run's totals would otherwise
// be printed as the header of a stored run's stderr — the same body/heading
// mismatch errTotal already had to fix.
func (m tuiModel) warnTotals() (lines, hosts int) {
	if m.histRunOpen() {
		seen := map[string]bool{}
		for _, e := range m.histLines {
			if e.warn {
				lines++
				seen[e.alias] = true
			}
		}
		return lines, len(seen)
	}
	return m.liveWarnTotals()
}

// liveWarnTotals is the streaming path's summary.
func (m tuiModel) liveWarnTotals() (lines, hosts int) {
	for _, n := range m.warns {
		if n > 0 {
			lines += n
			hosts++
		}
	}
	return lines, hosts
}

// tailFor returns the last n lines a host produced, used as its FAIL text.
func (m tuiModel) tailFor(alias string, n int) string {
	var keep []string
	for _, e := range m.logs {
		if e.alias != alias {
			continue
		}
		low := strings.ToLower(e.line)
		if strings.HasPrefix(low, "hint:") || strings.HasPrefix(low, "advice:") {
			continue
		}
		keep = append(keep, e.line)
	}
	if len(keep) > n {
		keep = keep[len(keep)-n:]
	}
	return joinTrim(keep)
}

// logActive is "the pane is open AND has something to show". The split only
// costs the host list its rows once output exists: the pane is ON by default
// so it is discoverable, but an empty box must not shrink the fleet view to a
// fifth to display nothing.
func (m tuiModel) logActive() bool { return m.logOpen && len(m.logEntries()) > 0 }

// errActive is its warning twin. It reads the COUNTER, not the projection —
// this is consulted from every height query.
func (m tuiModel) errActive() bool { return m.errOpen && m.errTotal() > 0 }

// errTotal is how many WARNING lines the ACTIVE source has. errCount is
// maintained incrementally as live lines arrive and is therefore zero for a
// capture read from disk — reading it directly made the pane render
// "no warnings" directly underneath the captured warning line it was
// supposed to be showing. Found by the demo frames, not by a unit test.
//
// The counter still serves the live path, where it exists to keep every
// height query off a 2000-entry filtered rebuild; the opened capture is
// counted once, when it is opened.
func (m tuiModel) errTotal() int {
	if m.histRunOpen() {
		return m.histErrCount
	}
	return m.errCount
}

// pane names the three stacked panels the operator composes.
type pane int

const (
	paneHost pane = iota
	paneLog
	paneErr
)

// visiblePanes is the tab cycle order: the host table, then the streams below.
func (m tuiModel) visiblePanes() []pane {
	var out []pane
	if m.hostOpen {
		out = append(out, paneHost)
	}
	if m.logOpen {
		out = append(out, paneLog)
	}
	if m.errOpen {
		out = append(out, paneErr)
	}
	return out
}

// togglePane flips one pane, REFUSING to hide the last visible one: a
// dashboard with nothing on it leaves no obvious key to bring it back.
func (m *tuiModel) togglePane(p pane) {
	open := map[pane]*bool{paneHost: &m.hostOpen, paneLog: &m.logOpen, paneErr: &m.errOpen}[p]
	if *open && len(m.visiblePanes()) == 1 {
		m.status = "at least one view must stay open"
		return
	}
	*open = !*open
	if !*open && m.focus == p {
		m.cycleFocus()
	}
	m.clampViewport()
}

// cycleFocus moves to the next VISIBLE pane, wrapping.
func (m *tuiModel) cycleFocus() {
	vis := m.visiblePanes()
	if len(vis) == 0 {
		return
	}
	for i, p := range vis {
		if p == m.focus {
			m.focus = vis[(i+1)%len(vis)]
			return
		}
	}
	m.focus = vis[0]
}

// logFocused reports whether the vim keys currently drive the log pane; it
// replaces the old logFocus field now that there are three panes to cycle.
func (m tuiModel) logFocused() bool { return m.focus == paneLog && m.logOpen }

// errFocused is its error-pane twin.
func (m tuiModel) errFocused() bool { return m.focus == paneErr && m.errOpen }

// bannerHeight is the intro panel: three hint lines inside two border rows.
// It is a constant because renderPanel clamps each line to one row, so the
// banner cannot grow no matter how many keys headerHints has to advertise.
const bannerHeight = 3 + 2

// listPanelChrome is the host table's two border rows plus its column header.
const listPanelChrome = 2 + 1

// listChrome is everything a host row must be paid for out of. The tail is
// measured rather than counted: the answers form and the confirm gate render
// where the one-line status bar normally sits.
func (m tuiModel) listChrome() int {
	return bannerHeight + listPanelChrome + m.tailHeight()
}

// streamBudget is the rows the stream panes have between them. It MEASURES the
// blocks above instead of predicting them: the arithmetic here has silently
// drifted before (a banner row, then panel borders), and every line of
// overflow is paid for by bubbletea dropping the banner off the top.
func (m tuiModel) streamBudget() int {
	used := lipgloss.Height(m.banner()) + m.tailHeight()
	if m.hostOpen {
		used += lipgloss.Height(m.listPanel())
	}
	// Each OPEN stream pane costs its frame whether or not it has body rows:
	// a pane with nothing to show still renders its one-line hint.
	if m.logOpen {
		used += logPanelChrome
	}
	if m.errOpen {
		used += logPanelChrome
	}
	return max0(m.vp.height - used)
}

// logHeight and errHeight split that budget. With both flowing it is halved,
// the odd row going to the log — it is the primary, and the error pane is a
// filtered view of the same buffer.
func (m tuiModel) logHeight() int {
	if !m.logOpen || !m.logActive() {
		return 0 // hidden, or collapsed to a single framed hint; no rows
	}
	b := m.streamBudget()
	if m.errActive() {
		return b - b/2
	}
	return b
}

func (m tuiModel) errHeight() int {
	if !m.errOpen || !m.errActive() {
		return 0
	}
	b := m.streamBudget()
	if m.logActive() {
		return b / 2
	}
	return b
}

// listHeight is the rows available to the host table.
func (m tuiModel) listHeight() int {
	if !m.hostOpen {
		return 0
	}
	if !m.logActive() && !m.errActive() {
		// Closed, or open-but-empty: the list keeps everything the fixed
		// chrome does not need.
		h := m.vp.height - m.listChrome()
		if m.logOpen {
			h -= logPanelChrome // the collapsed hint line and its frame
		}
		if m.errOpen {
			h -= logPanelChrome
		}
		return maxInt(1, h)
	}
	h := m.vp.height/5 - 2 // top ~20% once logs are flowing, less its border
	if h < 3 {
		h = 3
	}
	// The list's floor must never push the log pane off the bottom: leave it
	// at least its frame plus one line of output.
	streams := 0
	if m.logOpen {
		streams++
	}
	if m.errOpen {
		streams++
	}
	return maxInt(1, minInt(h, m.vp.height-m.listChrome()-streams*logPanelChrome-1))
}

// ---- log navigation -------------------------------------------------------

// streamNav is a handle on whichever stream pane currently owns the vim keys:
// pointers to its scroll state plus the slice it scrolls over. One set of
// motions then serves both panes, so the log and the error pane cannot drift
// apart in how they scroll, follow, or search.
type streamNav struct {
	entries []logEntry
	follow  *bool
	top     *int
	search  *searchState
	height  int
	label   string // named in the "no matches" status
}

// focusedStream returns the focused pane's navigation handle, or false when
// the host list has the keys.
func (m *tuiModel) focusedStream() (streamNav, bool) {
	switch {
	case m.logFocused():
		return streamNav{
			entries: m.logEntries(), follow: &m.logFollow, top: &m.logTop,
			search: &m.logSearch, height: m.logHeight(), label: "log",
		}, true
	case m.errFocused():
		return streamNav{
			entries: m.errEntries(), follow: &m.errFollow, top: &m.errTop,
			search: &m.errSearch, height: m.errHeight(), label: "error pane",
		}, true
	}
	return streamNav{}, false
}

// streamMatches are the pane's entry indexes matching its own search pattern.
func streamMatches(nav streamNav) []int {
	if nav.search.re == nil {
		return nil
	}
	var out []int
	for i, e := range nav.entries {
		if nav.search.re.MatchString(e.alias + " " + e.line) {
			out = append(out, i)
		}
	}
	return out
}

// logMatches are the log buffer's indexes matching its own pattern.
func (m tuiModel) logMatches() []int {
	return streamMatches(streamNav{entries: m.logEntries(), search: &m.logSearch})
}

// streamJump moves the pane to the next/previous match, wrapping. It stops
// following, or the tail would immediately yank the match off screen.
func (m *tuiModel) streamJump(nav streamNav, d int) {
	idx := streamMatches(nav)
	if len(idx) == 0 {
		m.status = "no matches in the " + nav.label
		return
	}
	*nav.follow = false
	cur := *nav.top
	if d > 0 {
		for _, i := range idx {
			if i > cur {
				*nav.top = i
				return
			}
		}
		*nav.top = idx[0]
		return
	}
	for k := len(idx) - 1; k >= 0; k-- {
		if idx[k] < cur {
			*nav.top = idx[k]
			return
		}
	}
	*nav.top = idx[len(idx)-1]
}

// streamTo moves the pane's viewport, clamped to the last FULL page (the
// same rule streamStart renders with), so scrolling down stops where the
// final line reaches the bottom instead of walking the pane down to one line.
// Any explicit move stops following.
func (m *tuiModel) streamTo(nav streamNav, i int) {
	*nav.follow = false
	if i < 0 {
		i = 0
	}
	if last := maxInt(0, len(nav.entries)-maxInt(1, nav.height)); i > last {
		i = last
	}
	*nav.top = i
}

// ---- the bubbletea Update -------------------------------------------------

// layoutSig is the shape of the frame: which panes are on screen and which
// view or dialog owns it. Update repaints the whole screen whenever it
// changes.
//
// Why: bubbletea's renderer repaints only the lines whose text changed since
// the last frame and skips the rest with a bare newline. That is right as
// long as the terminal holds exactly the rows bubbletea painted. A terminal
// whose usable rows differ from what it reported (a mobile client with its
// own bar over the bottom row is the live case) scrolls a full-height frame
// by one, and from then on every skipped line shows its scrolled-up content
// while changed lines land at the right row — the host list grows two older
// rows above the live ones and the log pane grows a second header. A layout
// change is when that mess shows, so it is when the frame is redrawn from a
// blank screen. Ordinary keys and later streamed lines never trigger it: a
// clear on every event would flicker (the clear itself costs one blank
// frame at the renderer's tick, which is why it is gated at all).
//
// The signature tracks what the height functions actually branch on. That
// is logActive/errActive — a pane open AND non-empty — not the raw open
// flags: the first streamed line of a session shrinks the host list to a
// fifth and grows the log pane from a one-line hint to the whole budget, a
// bigger shift than any toggle, though no pane was touched.
type layoutSig struct {
	mode                 tuiMode
	host, log, err, hist bool
	logAct, errAct       bool   // logActive()/errActive(): the heights key on these
	run                  string // the opened history capture, "" for the list
}

func (m tuiModel) layoutSig() layoutSig {
	mode := m.mode
	if mode == modeSearch {
		// The search prompt reuses the status row: no geometry changes on
		// `/` or its enter/esc, and a clear there would only flicker.
		mode = modeNormal
	}
	return layoutSig{
		mode: mode, host: m.hostOpen, log: m.logOpen, err: m.errOpen,
		logAct: m.logActive(), errAct: m.errActive(), hist: m.histOn, run: m.histPath,
	}
}

// Update is update plus the repaint rule above; every message goes through
// update, and the ClearScreen rides next to whatever it returned.
func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	before := m.layoutSig()
	next, cmd := m.update(msg)
	nm, ok := next.(tuiModel)
	if !ok {
		return next, cmd
	}
	// A quit waiting on cancelled updates fires on whichever message
	// released the last of them. It waits on updates only: a wake ladder
	// was never cancelled and must not hold the exit.
	if nm.quitting && len(nm.inFlightUpdates()) == 0 {
		return nm, tea.Quit
	}
	// A first q answered by the updates ending on their own must not turn a
	// later, unrelated q into "cancel everything".
	if nm.quitReq && !nm.quitting && !nm.busy() {
		nm.quitReq = false
	}
	if nm.layoutSig() != before {
		return nm, tea.Batch(cmd, tea.ClearScreen)
	}
	return nm, cmd
}

func (m tuiModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case sudoCheckMsg:
		return m.applySudoCheck(msg)
	case tea.WindowSizeMsg:
		m.vp.height, m.vp.width = msg.Height, msg.Width
		m.clampViewport()
		return m, nil

	case hostRowMsg:
		delete(m.pending, msg.row.Alias)
		m.setRow(msg.row)
		m.resort()
		return m, nil

	case wakeDoneMsg:
		// Release the claim FIRST and unconditionally: a host left owned by a
		// failed ladder would be skipped by every later refresh, silently
		// freezing its row for the rest of the session.
		delete(m.waking, msg.alias)
		if msg.woke {
			m.status = fmt.Sprintf("%s woke via %s", msg.alias, msg.via)
		} else {
			m.status = fmt.Sprintf("%s stayed unreachable", msg.alias)
		}
		// Re-poll so the row shows its real drift class, not the stale
		// unreachable verdict that triggered the wake.
		m.pending[msg.alias] = true
		return m, pollHostWake(m.hosts[msg.alias], m.peersFor(msg.alias), m.run, m.base, m.wake)

	case precheckMsg:
		// Route the host. The precheck answers "can sudo run without being
		// asked?" — but a credential the operator supplied answers the same
		// question, because the background lane primes with it. Sending a
		// password-needing host to the interactive lane when we HAVE its
		// password defeats the whole point of collecting one: the operator
		// typed a password and was prompted for it anyway (live defect).
		if m.cancelReq[msg.alias] {
			delete(m.cancelReq, msg.alias)
			m.updating[msg.alias] = updState{phase: updCancelled}
			delete(m.dotCleared, msg.alias)
			return m, nil
		}
		m.updating[msg.alias] = updState{phase: updQueued}
		if msg.interactive && !m.ans.needsSudo() {
			m.iaQueue = append(m.iaQueue, msg.alias)
			m.iaTotal++
		} else {
			m.bgQueue = append(m.bgQueue, msg.alias)
		}
		return m, m.pump()

	case streamStartedMsg:
		m.streams[msg.alias] = msg.st
		if msg.cancel != nil {
			if m.cancels == nil {
				m.cancels = map[string]context.CancelFunc{}
			}
			m.cancels[msg.alias] = msg.cancel
			if m.cancelReq[msg.alias] {
				delete(m.cancelReq, msg.alias)
				msg.cancel()
			}
		}
		return m, tea.Batch(readLine(msg.alias, msg.st), awaitDone(msg.alias, msg.st))

	case historyOpenedMsg:
		// Drop an answer the operator has already walked away from.
		if !m.histOn || msg.path != m.histPending {
			return m, nil
		}
		m.histPending = ""
		if msg.err != nil {
			m.status = fmt.Sprintf("history: %v", msg.err)
			return m, nil
		}
		m.histPath = msg.path
		m.histLines = captureEntries(msg.host, msg.cap, msg.day)
		// msg.cap.Warnings, not len(msg.cap.Stderr()): the pane shows WARNINGS
		// now (Change A), and Warnings is the exact count histindex.Read already
		// computed with the same WarnFilter captureEntries uses per line below —
		// so the header total and the entries captureEntries hands the pane can
		// never disagree.
		m.histErrCount = msg.cap.Warnings
		// A freshly opened capture reads from its start, not its tail: unlike a
		// live stream there is no "newest" to follow, and the beginning is where
		// the run explains itself. The live pane's own follow state is
		// remembered so closing the run hands it back as it was, rather than
		// frozen at line 1 of a buffer that is still growing.
		m.liveFollow, m.liveErrFollow = m.logFollow, m.errFollow
		m.logFollow, m.logTop = false, 0
		m.errFollow, m.errTop = false, 0
		return m, nil
	case historyLoadedMsg:
		// Drop an answer to a request the operator has already moved on from.
		if !sameScope(msg.scope, m.histScope) {
			return m, nil
		}
		if msg.err != nil {
			// A failed scan is SAID. An empty list that silently meant "I
			// could not read the directory" is the same class of lie as
			// calling an unobserved run clean.
			m.status = fmt.Sprintf("history: %v", msg.err)
			m.histOn = false
			return m, nil
		}
		m.histRuns = msg.runs
		m.histCursor = ""
		// The run list has its OWN offset; the host viewport is meaningless
		// here and clampViewport recomputes it from the host cursor.
		m.histTop = 0
		if len(msg.runs) > 0 {
			// Newest first: "what happened last" is the question someone
			// opening history is nearly always asking.
			m.histCursor = msg.runs[0].Path
		}
		return m, nil
	case logLineMsg:
		m.appendLogLine(msg.alias, msg.line, msg.stderr)
		// Re-issue the reader: one Cmd per line is what turns the channel into
		// a stream of messages without a goroutine touching the model.
		return m, readLine(msg.alias, m.streams[msg.alias])

	case logEOFMsg:
		delete(m.streams, msg.alias)
		return m, nil

	case bgUpdateDoneMsg:
		delete(m.cancels, msg.alias)
		delete(m.cancelReq, msg.alias)
		// A cancelled run stops here: it is neither a failure nor a host to
		// reroute to the interactive lane.
		if isCancelled(msg.err) {
			return m, m.finishUpdate(msg.alias, msg.log, msg.err)
		}
		// A step the Background lane cannot service (ErrNoTerminal) is not a
		// failure — it just needs a real terminal, so the host moves to the
		// interactive queue instead of landing on the row as FAIL.
		if errors.Is(msg.err, errNeedsTerminal) {
			if m.running > 0 {
				m.running--
			}
			m.updating[msg.alias] = updState{phase: updQueued}
			m.iaQueue = append(m.iaQueue, msg.alias)
			m.iaTotal++
			return m, m.pump()
		}
		// sudoGate's child-process check (see tui_cmds.go) failed: the
		// credential primed for this session does not reach install.sh's own
		// children, so running install.sh in the background would silently
		// skip every privileged step (the live defect this fix addresses).
		// Route to the interactive queue instead — a real pty gets sudo's
		// normal tty-keyed timestamp, which install.sh's children DO share.
		if sudoGateFailed(msg.err) {
			if m.running > 0 {
				m.running--
			}
			m.updating[msg.alias] = updState{phase: updQueued}
			m.iaQueue = append(m.iaQueue, msg.alias)
			m.iaTotal++
			// With the sudoers fixup on, the run may already have announced an
			// install: say that it was tried and undone rather than blame tty
			// keying, which is no longer the explanation.
			why := "sudo credential does not reach child processes on this host (timestamp_type=tty without a tty)"
			if errors.Is(msg.err, errSudoFixupInert) {
				why = "sudo credential still does not reach child processes after installing " + sudoersDropIn + " (removed again — is /etc/sudoers.d included from /etc/sudoers?)"
			}
			m.status = fmt.Sprintf("%s: %s — using the terminal lane", msg.alias, why)
			return m, m.pump()
		}
		// The tail of the streamed output is the row's failure explanation —
		// the same text the non-streaming path used to capture at the end.
		log := msg.log
		if log == "" {
			log = m.tailFor(msg.alias, 3)
		}
		if e := explainExit(msg.err); e != "" && msg.err != nil {
			log = strings.TrimSpace(e + " " + log)
		}
		return m, m.finishUpdate(msg.alias, log, msg.err)

	case herdrProbeMsg:
		if m.herdrAsking != msg.alias {
			return m, nil // not the question in flight: nothing is waiting on it
		}
		m.herdrAsking, m.status = "", ""
		switch {
		case msg.off && msg.inHerdr:
			m.status = fmt.Sprintf("%s: %s", msg.alias, herdrDisabledDetail)
		case msg.off:
			m.status = fmt.Sprintf("%s: its herdr server guard is in place (gff herdr.server.enabled=false there) — `s` for a plain ssh session", msg.alias)
		case m.inFlight(msg.alias):
			// an update took the host while it was being asked; same rule as the key
			m.status = fmt.Sprintf("%s is being updated — try S again when it is done", msg.alias)
		case m.cursor != msg.alias:
			// the operator moved on while the host was thinking: do not grab the
			// terminal for a row they are no longer on
			m.status = fmt.Sprintf("%s answered after you moved on — S on its row to attach", msg.alias)
		default:
			return m, herdrHandoff(msg.bin, msg.alias, msg.inHerdr)
		}
		return m, nil

	case execDoneMsg:
		if msg.ssh {
			if msg.note != "" {
				m.status = msg.note
			}
			// An ssh visit returns with the terminal restored; re-poll so the
			// row reflects anything the operator changed by hand.
			return m, pollHost(m.hosts[msg.alias], m.run, m.base)
		}
		return m, m.finishUpdate(msg.alias, "", msg.err)

	case spinnerTickMsg:
		m.spinner = spinFrames[int(msg)%len(spinFrames)]
		return m, spinnerTick(int(msg) + 1)

	case tea.KeyMsg:
		return route(m, msg)
	}
	return m, nil
}
