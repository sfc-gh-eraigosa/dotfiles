package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/updexec"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/updplan"
)

// exitErrorForReports is nil when every host's report is ok, else an error
// naming how many hosts were not updated. Kept separate from runUpdate so it
// is testable without a runner or a plan.
func exitErrorForReports(reports []updexec.HostReport) error {
	var failures int
	for _, r := range reports {
		if r.Failed() {
			failures++
		}
	}
	if failures == 0 {
		return nil
	}
	return fmt.Errorf("%d host(s) not updated", failures)
}

// statusLabel renders a Result's Status per spec F8: ok|FAIL|skip|dep-fail,
// plus cancelled for a step the operator stopped.
func stepStatusLabel(s updexec.Status) string {
	switch s {
	case updexec.OK:
		return "ok"
	case updexec.Failed:
		return "FAIL"
	case updexec.Skipped:
		return "skip"
	case updexec.DepFailed:
		return "dep-fail"
	case updexec.Cancelled:
		return "cancelled"
	default:
		return string(s)
	}
}

// printHostReport renders one host's report per spec F8: "=== host ===" then
// one line per step, then "log: <path>" when the run left a capture. p is
// no longer consulted for the retry budget — Result.MaxAttempts carries it
// directly, set by the executor at every return point of runWithRetry (and
// runRestore's fixed policy), so this no longer guesses it from a
// ".restore" id suffix plus a hardcoded 3.
func printHostReport(w io.Writer, p updplan.Plan, rep updexec.HostReport) {
	_ = p // kept for call-site/API stability; no longer used for the retry budget
	fmt.Fprintf(w, "=== %s ===\n", rep.Host)
	for _, res := range rep.Results {
		var parts []string
		parts = append(parts, stepStatusLabel(res.Status), res.Step)
		if res.Status == updexec.OK || res.Status == updexec.Failed {
			parts = append(parts, fmt.Sprintf("[exit %d]", res.Exit))
		}
		if total := res.MaxAttempts; total > 1 || res.Attempts > 1 {
			if total < res.Attempts {
				total = res.Attempts
			}
			parts = append(parts, fmt.Sprintf("[attempt %d/%d]", res.Attempts, total))
		}
		if res.TimedOut {
			parts = append(parts, "[timeout]")
		}
		parts = append(parts, res.Duration.String())
		note := res.Reason
		if note == "" && len(res.Notes) > 0 {
			note = strings.Join(res.Notes, "; ")
		}
		// A fleet-defined exit code is explained in words, the same words the
		// TUI row uses: "exit status 94" in a log read an hour later says
		// nothing, and the Notes that would have explained it lose to Reason.
		if why := explainExitCode(res.Exit); why != "" && !res.OnWorkstation && !strings.Contains(note, why) {
			if note == "" {
				note = why
			} else {
				note = note + " — " + why
			}
		}
		if note != "" {
			parts = append(parts, note)
		}
		fmt.Fprintln(w, strings.Join(parts, "  "))
		for _, l := range res.Warnings {
			fmt.Fprintf(w, "    WARNING: %s\n", l)
		}
	}
	if rep.Output != "" {
		fmt.Fprintf(w, "log: %s\n", rep.Output)
	}
}

// printDryRun prints the plan source and, for every step in Order(), the
// exact script(s) that WOULD be sent plus its effective timeout/retry — and
// touches no runner at all, so it is structurally incapable of sending
// anything.
func printDryRun(w io.Writer, p updplan.Plan, local updplan.Local, reset bool) error {
	return printDryRunFor(w, p, local, reset, "", inputValues{})
}

// printDryRunFor is printDryRun with the host and answered inputs, so the
// preview shows the preamble a real run would prepend — the exports, and
// crucially the `gff set` calls, which CHANGE the host. --dry-run is the
// trust boundary ("print every effective script and send nothing"), so a
// step whose effective script grew a host-mutating prefix has to show it.
// Confidential values are never printed: they are read from stdin, so the
// text carries the `read`, not the value.
func printDryRunFor(w io.Writer, p updplan.Plan, local updplan.Local, reset bool, host string, vals inputValues) error {
	fmt.Fprintf(w, "plan: %s\n", p.Source)
	// cmd carries no script-selection logic of its own: Executor.Scripts is
	// the SAME builder that runSync/runRun/runGhAuth call, so dry-run can
	// no longer drift from what a live run would actually send (the leaf D
	// review finding: this used to re-implement the per-kind selection and
	// disagreed with it).
	ex := updexec.Executor{Local: local, Reset: reset}
	for _, st := range p.Order() {
		fmt.Fprintf(w, "=== %s (%s) ===\n", st.ID, st.Kind)
		scripts, err := ex.Scripts(p, st)
		if err != nil {
			return err
		}
		pre, err := inputPreamble(p, st, host, vals)
		if err != nil {
			return err
		}
		for _, ls := range scripts {
			script := ls.Script
			// Only a run step carries the preamble, the same rule
			// Console.runScript applies.
			if pre != "" && st.Kind == updplan.KindRun {
				script = pre + script
			}
			fmt.Fprintf(w, "  %s: %s\n", ls.Label, script)
		}
		fmt.Fprintf(w, "  timeout=%s retry=%d on=%v\n", st.Timeout, st.Retry.Attempts, st.Retry.On)
	}
	return nil
}

// jsonUpdateOutput is --json's document shape: the plan source plus every
// host's report, verbatim.
type jsonUpdateOutput struct {
	Plan    string               `json:"plan"`
	Reports []updexec.HostReport `json:"reports"`
}

// printJSONReport writes reports as the sole output, nothing else — per
// spec F8, "--json ... nothing else".
func printJSONReport(w io.Writer, p updplan.Plan, reports []updexec.HostReport) error {
	b, err := json.MarshalIndent(jsonUpdateOutput{Plan: p.Source, Reports: reports}, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}

// noCredentialsMarks are what git prints when an HTTPS remote wants a
// credential, nothing offers one, and there is no terminal to ask on: the
// first form for a bare URL, the second when the URL already names the user.
var noCredentialsMarks = []string{
	"could not read Username for 'https://",
	"could not read Password for 'https://",
}

// credentialHint explains a host whose failed step was git finding no HTTPS
// credential, when the host ran over ssh (via is "", transportOf's ssh case,
// taken before the run). One cause hides behind it: the host IS this machine
// and ran over ssh to itself, where the macOS keychain holding gh's token is
// locked, while `gh auth status` passes in the operator's own shell (#506).
// Only the failed step's own section of the capture is read, so a credential
// error a step shrugged off does not explain a later, different failure.
// readLog reads the capture; no capture means no hint.
func credentialHint(rep updexec.HostReport, via string, readLog func(string) ([]byte, error)) string {
	if via != "" || rep.Output == "" || readLog == nil {
		return ""
	}
	step := ""
	for _, r := range rep.Results {
		if r.Status == updexec.Failed && !r.OnWorkstation { // that one ran here, not over ssh
			step = r.Step
			break
		}
	}
	if step == "" {
		return ""
	}
	b, err := readLog(rep.Output)
	if err != nil || !hasNoCredentialsMark(stepSection(string(b), step)) {
		return ""
	}
	h := rep.Host
	return fmt.Sprintf("hint: git on %s found no HTTPS credential (step %s ran over ssh).\n"+
		"  if %s is the machine you are on, it ran over ssh to itself, where the macOS keychain holding gh's token is locked:\n"+
		"    compare `ssh -G %s | grep ^hostname` with `hostname` (and on a Mac `scutil --get LocalHostName`); make the ssh HostName one of them\n"+
		"  otherwise give git a credential helper on %s (for GitHub: `gh auth setup-git` there)\n", h, step, h, h, h)
}

// stepSection is the part of a capture between step's `=== step <id> (` banner
// and the next banner, or "" when the capture has no banner for it.
func stepSection(capture, step string) string {
	start := strings.Index(capture, "=== step "+step+" (")
	if start < 0 {
		return ""
	}
	rest := capture[start+len("=== step "):]
	if end := strings.Index(rest, "=== step "); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

func hasNoCredentialsMark(s string) bool {
	for _, m := range noCredentialsMarks {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}
