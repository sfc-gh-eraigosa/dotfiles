package cmd

import (
	"fmt"
	"os"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// The `?` overlay's sections, in display order. A short terminal drops whole
// sections from the END, so the access keys — the ones you reach for when a
// host is broken — come first and navigation (which every vim user already
// knows) goes before General's two keys, which the header strip always shows.
const (
	grpSSH     = "SSH & access"
	grpUpdate  = "Update & recover"
	grpPanes   = "Panes & history"
	grpSearch  = "Search & select"
	grpNav     = "Navigate"
	grpGeneral = "General"
)

var helpGroups = []string{grpSSH, grpUpdate, grpPanes, grpSearch, grpNav, grpGeneral}

// keyHelp is the single source of truth for the keymap: both the always-visible
// header strip and the `?` overlay render from it, so a key can never again be
// implemented and documented in the overlay while staying invisible on screen
// (which is exactly how the log pane shipped undiscoverable).
//
// icon is a visual anchor next to the letter — the letter stays authoritative,
// the icon just makes the strip scannable. hdr marks the few that earn a place
// in the always-on header; the rest live in the overlay.
//
// group places the key in a `?` overlay section (helpGroups gives the order).
// Keys that fix the same kind of problem sit together — everything about
// getting INTO a host is one block — so the order of this table can stay what
// the header strip needs without scattering the overlay.
var keyHelp = []struct {
	icon, keys, what string
	hdr              bool
	group            string
}{
	{"❓", "?", "toggle this help", true, grpGeneral},
	{"🔍", "/", "regex search (smartcase)", true, grpSearch},
	{"●", "space", "toggle selection", true, grpSearch},
	{"🚀", "u", "update selection (or cursor)", true, grpUpdate},
	{"🛑", "ctrl+c", "cancel running updates", false, grpUpdate},
	{"📜", "l", "show / hide the streaming log pane", true, grpPanes},
	{"🗂️", "h", "show / hide the host list", true, grpPanes},
	{"⚠️", "e", "stderr pane · in confirm: answers", true, grpPanes},
	{"🖥️", "s", "ssh session (primes a password host)", true, grpSSH},
	{"🐑", "S", "herdr --remote · in herdr: machine add", false, grpSSH},
	{"\U0001f5c3\ufe0f", "H", "history of past runs", true, grpPanes},
	{"🔄", "r", "refresh", true, grpUpdate},
	{"🚪", "q", "quit (cancels updates first)", true, grpGeneral},
	{"⬍", "j / k / ↓ / ↑", "move cursor", false, grpNav},
	{"⤒", "gg / G", "first / last host", false, grpNav},
	{"⇟", "ctrl+d / ctrl+u", "half page down / up", false, grpNav},
	{"⇞", "ctrl+f / ctrl+b", "page down / up", false, grpNav},
	{"➡️", "n / N", "next / previous match", false, grpSearch},
	{"◉", "a", "select all (honours the search)", false, grpSearch},
	{"📖", "J / K", "scroll the log pane (G follows)", false, grpPanes},
	{"◍", "v", "visual range select", false, grpSearch},
	{"\u23ce", "enter", "open the history run at the cursor", false, grpPanes},
	{"⎋", "esc", "close run · leave history · clear", false, grpSearch},
	{"⏰", "w", "wake selection (or cursor)", false, grpUpdate},
	{"📥", "p", "pull ssh config FROM cursor host", false, grpSSH},
	{"📤", "P", "push ssh config TO cursor host", false, grpSSH},
	{"🔑", "A", "authorize your key (ssh-copy-id)", false, grpSSH},
	{"🔏", "T", "trust a changed host key (fleet trust)", false, grpSSH},
	{"🗑️", "F", "forget answers + saved prefs", false, grpUpdate},
	{"⇥", "tab / enter", "answer form: next field", false, grpUpdate},
}

// quitKey is q (and ctrl+c with nothing to cancel). Quitting mid-update
// would orphan work the operator can't see — the local ssh dies with fleet
// and the remote job stops wherever its next write lands — so a busy
// dashboard asks first, then cancels every update and exits once they have
// stopped; a third press exits without waiting.
func quitKey(m tuiModel) (tea.Model, tea.Cmd) {
	switch {
	case m.quitting:
		return m, tea.Quit
	case !m.busy():
		return m, tea.Quit
	case !m.quitReq:
		m.quitReq = true
		m.status = "updates in progress — press q again to cancel them and quit"
		return m, nil
	}
	n := m.cancelUpdates(m.inFlightUpdates())
	if n == 0 {
		return m, tea.Quit // busy only with wakes: nothing to wait for
	}
	m.quitting = true
	m.status = fmt.Sprintf("cancelling %s — quitting when they stop (q again quits now)", plural(n, "update"))
	return m, nil
}

// route owns every keystroke. Mode comes first: a key typed in search is text,
// not a motion — the bug class this structure exists to prevent.
func route(m tuiModel, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.mode {
	case modeHelp:
		m.mode = modeNormal // any key closes
		return m, nil
	case modeSearch:
		return routeSearch(m, k)
	case modeAnswers:
		return routeAnswers(m, k)
	case modeConfirm:
		return routeConfirm(m, k)
	}
	return routeNormal(m, k)
}

// routeAnswers drives the pre-wave form. It is deliberately its own mode: the
// sudo field accepts arbitrary text (including 'j', 'y', 'q'…) and none of it
// may leak into a normal-mode action.
func routeAnswers(m tuiModel, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		// Backs OUT of the form; it does NOT forget. Answers persist for the
		// session so a fleet-wide update applies the same ones to every wave —
		// `F` in normal mode is the deliberate way to forget them. A check
		// still in flight is orphaned: its verdict must not reopen the form.
		m.dropSudoCheck()
		m.mode = modeNormal
		m.status = "update cancelled"
		return m, nil
	case "tab", "down":
		m.ansField = (m.ansField + 1) % answerFieldCount
		return m, nil
	case "shift+tab", "up":
		m.ansField = (m.ansField + answerFieldCount - 1) % answerFieldCount
		return m, nil
	case "enter":
		// Advance field by field; committing from the last one opens the
		// confirm strip, so there is always one final look before anything runs.
		if m.ansField < answerFieldCount-1 {
			m.ansField++
			return m, nil
		}
		// A verdict is already on its way: a second enter would only fire a
		// second `sudo -S -v` at the host (and a second strike on its
		// faillock). The one in flight decides.
		if m.sudoChecking {
			return m, nil
		}
		// Persist the non-secret preferences as the form commits, so the next
		// session starts where this one left off. A failed write is not worth
		// interrupting a wave for — it costs a retype next time, nothing more.
		_ = saveAnswers(m.ansPath, m.ans)

		// Prove the credential against ONE host before the wave rather than
		// letting every host discover the typo for itself. An empty password
		// is a deliberate answer ("skip privileged steps"), not something to
		// check, and a credential already proven this session is not re-asked.
		if m.ans.needsSudo() && !m.sudoChecked {
			if targets := m.updateTargets(); len(targets) > 0 {
				m.sudoChecking = true
				m.sudoCheckSeq++
				m.status = fmt.Sprintf("checking the sudo password on %s…", targets[0])
				return m, checkSudo(m.run, targets[0], m.ans.secret(), m.sudoCheckSeq)
			}
		}
		m.mode = modeConfirm
		return m, nil
	}

	switch m.ansField {
	case fieldSudo:
		// Any edit invalidates both a verdict already given and one still in
		// flight: the host was asked about a different password.
		if k.String() == "backspace" {
			m.ans.trimSecret()
			m.dropSudoCheck()
		} else if r := k.Runes; len(r) > 0 {
			m.ans.appendSecret(string(r))
			m.dropSudoCheck()
		}
	case fieldWindows:
		// Fixed choices, not free text: these map onto install.sh's own y/n/s.
		switch k.String() {
		case "y", "n", "s":
			m.ans.windows = k.String()
		case " ", "right", "left":
			m.ans.windows = cycle(m.ans.windows, []string{"", "n", "s", "y"}, k.String() != "left")
		}
	case fieldWslnet:
		// Mirrors install.sh's WSLNET_ANSWER modes; "" (unset) means skip.
		switch k.String() {
		case "o":
			m.ans.wslnet = "off"
		case "n":
			m.ans.wslnet = "nat"
		case "b":
			m.ans.wslnet = "bridged"
		case "m":
			m.ans.wslnet = "mirrored"
		case " ", "right", "left":
			m.ans.wslnet = cycle(m.ans.wslnet, []string{"", "off", "nat", "bridged", "mirrored"}, k.String() != "left")
		}
	case fieldReset:
		switch k.String() {
		case "y", "n":
			m.ans.reset = k.String()
		case " ", "right", "left":
			m.ans.reset = cycle(m.ans.reset, []string{"", "n", "y"}, k.String() != "left")
		}
	case fieldGemini:
		switch k.String() {
		case "y":
			m.ans.gemini = "yes"
		case "k":
			m.ans.gemini = "keep"
		case "n":
			m.ans.gemini = "skip"
		case " ", "right", "left":
			m.ans.gemini = cycle(m.ans.gemini, []string{"", "skip", "keep", "yes"}, k.String() != "left")
		}
	}
	return m, nil
}

// cycle steps through a fixed option ring in either direction.
func cycle(cur string, ring []string, fwd bool) string {
	i := 0
	for j, v := range ring {
		if v == cur {
			i = j
			break
		}
	}
	if fwd {
		return ring[(i+1)%len(ring)]
	}
	return ring[(i+len(ring)-1)%len(ring)]
}

func routeSearch(m tuiModel, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	// The focused pane owns the pattern, so searching one pane never disturbs
	// a host filter or another pane's pattern.
	nav, inStream := m.focusedStream()
	st := &m.search
	if inStream {
		st = nav.search
	}
	switch k.String() {
	case "esc":
		*st = searchState{}
		m.mode = modeNormal
	case "enter":
		st.committed = true
		m.mode = modeNormal
		if st.re != nil {
			if inStream {
				m.streamJump(nav, 1)
			} else {
				m.jumpMatch(1)
			}
		}
	case "backspace":
		if n := len(st.input); n > 0 {
			st.input = st.input[:n-1]
			compileInto(st)
		}
	default:
		if r := k.Runes; len(r) > 0 {
			st.input += string(r)
			compileInto(st)
		}
	}
	return m, nil
}

func routeConfirm(m tuiModel, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "e":
		// Correct a remembered set without throwing it away first.
		m.ansField = fieldSudo
		m.mode = modeAnswers
		return m, nil
	case "enter", "y", "Y":
		// enter is the primary: it is what the answer form hands off to, so the
		// whole flow ends on the same key it was driven with.
		targets := m.updateTargets()
		m.mode = modeNormal
		return m, m.startUpdate(targets)
	default: // n, esc, anything else — declining must change nothing
		m.mode = modeNormal
		m.status = "update cancelled"
		return m, nil
	}
}

// pendingG tracks the first `g` of a `gg` sequence. Any other key cancels it.
var pendingG bool

func routeNormal(m tuiModel, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := k.String()
	if key != "ctrl+c" {
		m.cancelArm = nil // only an immediate second ctrl+c confirms a cancel
	}

	if pendingG {
		pendingG = false
		if key == "g" {
			// gg goes to the top of whichever pane has the keys.
			if nav, ok := m.focusedStream(); ok {
				m.streamTo(nav, 0)
			} else {
				m.moveTo(0)
			}
			return m, nil
		}
		// fall through: the pending g is cancelled, this key acts normally
	}

	// With a stream pane focused, the vim keys drive IT instead of the host
	// list, so a long install log is navigable with the same muscle memory.
	// One block for both panes: the log and the error pane differ only in
	// which state they own, so their motions cannot drift apart.
	if nav, ok := m.focusedStream(); ok {
		switch key {
		case "j", "down":
			m.streamTo(nav, *nav.top+1)
			return m, nil
		case "k", "up":
			m.streamTo(nav, *nav.top-1)
			return m, nil
		case "ctrl+d":
			m.streamTo(nav, *nav.top+maxInt(1, nav.height/2))
			return m, nil
		case "ctrl+u":
			m.streamTo(nav, *nav.top-maxInt(1, nav.height/2))
			return m, nil
		case "ctrl+f", "pgdown":
			m.streamTo(nav, *nav.top+maxInt(1, nav.height))
			return m, nil
		case "ctrl+b", "pgup":
			m.streamTo(nav, *nav.top-maxInt(1, nav.height))
			return m, nil
		case "g":
			pendingG = true
			return m, nil
		case "G":
			// Jumping to the end means "show me the newest", which is exactly
			// what following does — so G resumes it rather than pinning a
			// stale offset that a still-running install would scroll past.
			*nav.follow = true
			return m, nil
		case "/":
			m.mode = modeSearch
			*nav.search = searchState{}
			return m, nil
		case "n":
			m.streamJump(nav, 1)
			return m, nil
		case "N":
			m.streamJump(nav, -1)
			return m, nil
		}
	}

	switch key {
	case "tab":
		m.cycleFocus()
		return m, nil
	case "ctrl+c":
		// ctrl+c interrupts: it cancels updates in flight, scoped like `u`.
		// With nothing to cancel it keeps its old meaning, quit.
		targets := m.cancelTargets()
		if len(targets) == 0 {
			return quitKey(m)
		}
		if !slices.Equal(m.cancelArm, targets) {
			m.cancelArm = targets
			m.status = fmt.Sprintf("ctrl+c again to cancel %s: %s — any other key keeps them running",
				plural(len(targets), "update"), strings.Join(targets, ", "))
			return m, nil
		}
		m.cancelArm = nil
		n := m.cancelUpdates(targets)
		m.status = fmt.Sprintf("cancelling %s: %s", plural(n, "update"), strings.Join(targets, ", "))
		return m, m.pump()
	case "q":
		return quitKey(m)
	case "g":
		pendingG = true
	case "G":
		// listLen, not len(m.rows): in history G means the OLDEST run.
		m.moveTo(m.listLen() - 1)
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	case "ctrl+d":
		m.move(m.visibleRows() / 2)
	case "ctrl+u":
		m.move(-m.visibleRows() / 2)
	case "ctrl+f", "pgdown":
		m.move(m.visibleRows())
	case "ctrl+b", "pgup":
		m.move(-m.visibleRows())
	case "/":
		m.mode = modeSearch
		m.search = searchState{}
	case "n":
		m.jumpMatch(1)
	case "N":
		m.jumpMatch(-1)
	case " ":
		if a, b, ok := m.visualRange(); ok {
			for i := a; i <= b; i++ {
				m.selectHost(m.rows[i].Alias)
			}
			m.vAnchor = nil
		} else if m.cursor != "" {
			if m.selected[m.cursor] {
				m.deselect(m.cursor)
			} else {
				m.selectHost(m.cursor)
			}
		}
	case "v":
		if m.cursor != "" {
			c := m.cursor
			m.vAnchor = &c
		}
	case "esc":
		// History unwinds ONE level at a time, before esc resumes its normal
		// meaning. Dropping straight out would lose the operator's place in a
		// run list they may have scrolled a long way down, and clearing the
		// selection on the way would discard the scoping that chose these
		// runs in the first place.
		if m.histRunOpen() {
			m.closeHistoryRun()
			return m, nil
		}
		if m.histOn {
			// Toggling off must be as complete as esc: histRunOpen() keys off
			// histPath alone, so leaving it set brought the dashboard back
			// with the stored capture still filling the panes while a live
			// update streamed into a buffer nobody could see.
			m.closeHistoryRun()
			m.histOn = false
			return m, nil
		}
		m.vAnchor = nil
		for alias := range m.selected {
			m.clearDot(alias) // leaving the selection clears the dot (see deselect)
		}
		m.selected = map[string]bool{}
		m.search = searchState{}
	case "enter":
		// Only meaningful on the run list: enter opens the run under the
		// cursor into the stream panes.
		if m.histOn && !m.histRunOpen() && m.histPending == "" {
			if r, ok := m.histAt(); ok {
				m.histPending = r.Path
				return m, openHistoryRun(r)
			}
		}
	case "u":
		// The form is asked once per session, not once per wave: retyping a
		// credential for every wave is what made a fleet-wide update apply
		// INCONSISTENT answers. Staleness is guarded by the confirm strip,
		// which shows exactly what is about to be applied.
		if len(m.updateTargets()) > 0 {
			// An empty credential ALWAYS prompts forward, even when the other
			// answers are remembered. Otherwise a session that had only ever
			// set `windows` counted as "remembered" and jumped straight to
			// confirm — so the wave ran with no credential, every privileged
			// step silently skipped, and the operator was never asked for the
			// one answer that cannot be defaulted.
			if m.ans.secretLen() == 0 || !m.ans.remembered() {
				m.ansField = fieldSudo
				m.mode = modeAnswers
			} else {
				m.mode = modeConfirm // `e` from there edits without discarding
			}
		}
	case "l":
		// Toggling off gives the rows back to whatever panes remain.
		m.togglePane(paneLog)
		m.logFollow = true
	case "h":
		m.togglePane(paneHost)
	case "e":
		m.togglePane(paneErr)
	case "J":
		// Scrolling stops the tail from yanking the view away mid-read.
		if m.logOpen {
			m.logFollow = false
			m.logTop = minInt(m.logTop+1, maxInt(0, len(m.logEntries())-1))
		}
	case "K":
		if m.logOpen {
			m.logFollow = false
			m.logTop = maxInt(0, m.logTop-1)
		}
	case "a":
		m.selectAllFiltered()
	case "F":
		// esc no longer forgets, so forgetting is explicit. Normal mode only:
		// in search or the answer form an F is a character the operator typed.
		// "Forget" means forget: the saved preferences go too, or a restart
		// would quietly bring back what the operator just discarded.
		m.ans = answers{}
		if m.ansPath != "" {
			_ = os.Remove(m.ansPath)
		}
		m.status = "answers forgotten"
	case "w":
		// Wake needs no confirm strip: it mutates nothing on the target, so
		// the worst case of a stray `w` is a few seconds of ICMP.
		if t := m.updateTargets(); len(t) > 0 {
			return m, m.startWake(t)
		}
	case "H":
		// History is a toggle, and leaving restores the dashboard untouched:
		// the alias cursor and the selection are never disturbed, because
		// history is a different VIEW of the same model, not a different
		// place in it.
		if m.histOn {
			// Toggling off must be as complete as esc: histRunOpen() keys off
			// histPath alone, so leaving it set brought the dashboard back
			// with the stored capture still filling the panes while a live
			// update streamed into a buffer nobody could see.
			m.closeHistoryRun()
			m.histOn = false
			return m, nil
		}
		m.histOn = true
		// Snapshot the scope now, by the same selection-or-cursor rule the
		// update and wake keys use. Re-reading it later would let moving the
		// cursor inside the run list silently change which runs it lists.
		m.histScope = m.updateTargets()
		m.histRuns, m.histCursor = nil, ""
		return m, loadHistory(m.logDir, m.histScope)
	case "s":
		// An ssh visit while the engine owns the host would race its update.
		if m.cursor != "" && !m.inFlight(m.cursor) {
			return m, sshShell(m.cursor)
		}
	case "S":
		// The herdr twin of `s`. Over a plain ssh session the REMOTE herdr owns
		// the clipboard and a copy never reaches this terminal; herdr --remote
		// runs the client here instead, so the same guard as `s` applies and
		// the only extra failure is a missing local client.
		if m.herdrAsking != "" {
			// one press, one handoff: a second S while a host is being asked
			// would queue a second client behind the first
			m.status = fmt.Sprintf("still asking %s whether its herdr server is on…", m.herdrAsking)
			return m, nil
		}
		if m.cursor != "" && !m.inFlight(m.cursor) {
			bin := m.herdrBin()
			if bin == "" {
				m.status = "herdr is not installed locally — `S` needs the client here (install.sh, or gff set install.tools.herdr true)"
				return m, nil
			}
			// herdr refuses a client inside one of its own panes ("nested
			// herdr is disabled by default") because two TUIs cannot share a
			// prefix. Stripping HERDR_* from the child would dodge that guard,
			// so inside herdr S takes the fleet-herdr-machines route: save the
			// host as a herdr machine (once) and let prefix+w switch the herdr
			// already open. The saved list decides which; a failed list is
			// reported, never guessed around.
			if m.inHerdr {
				saved, err := m.herdrMachines(bin)
				if err != nil {
					m.status = fmt.Sprintf("herdr machine list failed (%v) — nothing added", err)
					return m, nil
				}
				if saved[m.cursor] {
					m.status = fmt.Sprintf("%s is already saved in herdr — prefix+w to switch to it", m.cursor)
					return m, nil
				}
				return m.herdrAsk(bin, m.cursor, true)
			}
			// Either way the host is asked first whether its herdr server is
			// turned off: its guard would refuse the client, so say why instead
			// of handing the terminal to a refusal (herdrProbeMsg).
			return m.herdrAsk(bin, m.cursor, false)
		}
	case "p", "P":
		// Config transfer is ONE-WAY and the direction is the keystroke: `p`
		// pulls FROM the cursor host, `P` pushes TO it. Both suspend the TUI
		// and run the CLI verb, so the diff is visible and every guard
		// (loopback, self-retarget, validation, confirmation) applies
		// identically from either entry point — the alternative, a second
		// confirm flow inside the TUI, would be a second place for those
		// guards to drift out of agreement.
		if m.canStartConfigAction() {
			dir := "pull"
			if k.String() == "P" {
				dir = "push"
			}
			return m, configShell(dir, m.cursor)
		}
	case "A":
		// The ONE case fleet cannot solve on its own: a host that answers and
		// refuses us needs our public key in its authorized_keys, and putting
		// it there requires the access we are trying to establish.
		//
		// So hand the real terminal to ssh-copy-id and let the operator type
		// the password into ssh's OWN prompt. ssh reads from /dev/tty by
		// design, precisely so a password cannot be piped — and that is a
		// feature here: no credential ever passes through fleet, so there is
		// no secret-handling code to get wrong.
		if m.canAuthorize() {
			return m, authorizeShell(m.cursor)
		}
	case "T":
		// The other auth fault: the host's key does not match known_hosts.
		// The fix is on THIS machine, so hand the terminal to `fleet trust`,
		// which shows both fingerprints and makes the operator type the alias.
		if m.canTrust() {
			return m, trustShell(m.cursor)
		}
	case "r":
		// r is also the way back from a finished wave: the dots stop showing
		// outcomes and show the selection again.
		m.showSelection()
		return m, m.refresh()
	case "?":
		m.mode = modeHelp
	}
	m.clampViewport()
	return m, nil
}
