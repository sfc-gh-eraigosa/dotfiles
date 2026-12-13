package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/app"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/gates"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/providers"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/record"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/review"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/signal"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/soak"
)

func newGatesCmd(e *env) *cobra.Command {
	var only []string
	var keep bool
	c := &cobra.Command{
		Use:   "gates <PR>",
		Short: "Run the land gates in order, with each command and its output as evidence",
		Long: `Runs reviews, ci, evidence, the config's extra gates, the merge rules, shipped and
soak, in that order, stopping at the first failure (--keep-going runs them all).
--only selects gates (comma list): before a merge use
--only reviews,ci,evidence,extra,rules; after it, --only shipped,soak.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, err := e.get()
			if err != nil {
				return err
			}
			pr, err := e.pr(a, args[0])
			if err != nil {
				return err
			}
			rep, err := gates.Run(ctx(c), a, pr, gates.Options{Only: splitList(only), Author: e.g.Author, KeepGoing: keep})
			if err != nil {
				return usage("%v", err)
			}
			if err := e.emit(c.OutOrStdout(), rep, func(w io.Writer) { printGates(w, rep) }); err != nil {
				return err
			}
			if !rep.OK {
				return fmt.Errorf("%w: %s", ErrFail, firstFailed(rep))
			}
			return nil
		},
	}
	c.Flags().StringSliceVar(&only, "only", nil, "gates to run: "+strings.Join(gates.Order, ","))
	c.Flags().BoolVar(&keep, "keep-going", false, "run every selected gate even after one fails")
	return c
}

func firstFailed(r *gates.Report) string {
	for _, g := range r.Results {
		if g.Status == gates.Fail {
			return "gate " + g.Gate + " failed"
		}
	}
	return "a gate failed"
}

func printGates(w io.Writer, rep *gates.Report) {
	fmt.Fprintf(w, "PR %s#%d %s %s\n", rep.Repo, rep.PR, rep.State, rep.URL)
	for _, g := range rep.Results {
		fmt.Fprintf(w, "\n[%s] %s\n", strings.ToUpper(g.Status), g.Gate)
		for _, ev := range g.Evidence {
			fmt.Fprintf(w, "  $ %s   (exit %d)\n", ev.Cmd, ev.Exit)
			if ev.Summary != "" {
				for _, l := range strings.Split(ev.Summary, "\n") {
					fmt.Fprintf(w, "    | %s\n", l)
				}
			}
		}
		for _, l := range g.Lines {
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
	if len(rep.BodyLines) > 0 {
		fmt.Fprintln(w, "\nPR body lines:")
		for _, l := range rep.BodyLines {
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
	verdict := "ALL GATES PASSED"
	if !rep.OK {
		verdict = "STOPPED: " + firstFailed(rep)
	}
	fmt.Fprintf(w, "\n%s\n", verdict)
}

// prOrCurrent returns --pr, else the current branch's PR.
func prOrCurrent(c *cobra.Command, e *env, a *app.App, flag string) (int, error) {
	if flag != "" {
		return e.pr(a, flag)
	}
	res, err := a.GH.Run(ctx(c), "pr", "view", "--json", "number", "--jq", ".number")
	if err != nil {
		return 0, usage("no --pr and no PR for this branch: %v", err)
	}
	return e.pr(a, strings.TrimSpace(res.Stdout))
}

func printReadings(w io.Writer, rs []signal.Reading, vs map[string]string) {
	for _, r := range rs {
		tag := "ok  "
		switch {
		case !r.Ran():
			tag = "note"
		case r.Exit != 0:
			tag = "FAIL"
		}
		extra := ""
		if v, ok := vs[r.Name]; ok && v != "-" {
			extra = "  [vs last known good: " + v + "]"
		}
		fmt.Fprintf(w, "  %s %s%s\n", tag, r.Name, extra)
		if r.Ran() {
			fmt.Fprintf(w, "       $ %s   (exit %d)\n", r.Cmd, r.Exit)
			for _, l := range strings.Split(r.Output, "\n") {
				if l != "" {
					fmt.Fprintf(w, "       | %s\n", l)
				}
			}
		} else {
			fmt.Fprintf(w, "       %s\n", r.Note)
		}
	}
}

func newLKGCmd(e *env) *cobra.Command {
	c := &cobra.Command{Use: "lkg", Short: "Record or show last_known_good (before the merge)"}
	var prFlag string
	rec := &cobra.Command{
		Use:   "record",
		Short: "Run revert.last_known_good's commands and store the readings",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			a, err := e.get()
			if err != nil {
				return err
			}
			pr, err := prOrCurrent(c, e, a, prFlag)
			if err != nil {
				return err
			}
			dir, err := a.StateDir(ctx(c), pr)
			if err != nil {
				return usage("%v", err)
			}
			l, err := soak.RecordLKG(ctx(c), a, pr, dir)
			if l == nil {
				return err
			}
			if eerr := e.emit(c.OutOrStdout(), l, func(w io.Writer) {
				if err != nil {
					fmt.Fprintf(w, "last_known_good for PR %d NOT recorded: a reading failed\n", pr)
				} else {
					fmt.Fprintf(w, "last_known_good for PR %d recorded in %s\n", pr, relOrAbs(a.Root, soak.LKGPath(dir)))
				}
				printReadings(w, l.Readings, nil)
			}); eerr != nil {
				return eerr
			}
			if err != nil {
				return fmt.Errorf("%w: %v", ErrFail, err)
			}
			return nil
		},
	}
	show := &cobra.Command{
		Use:   "show",
		Short: "Print the recorded last_known_good",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			a, err := e.get()
			if err != nil {
				return err
			}
			pr, err := prOrCurrent(c, e, a, prFlag)
			if err != nil {
				return err
			}
			dir, err := a.StateDir(ctx(c), pr)
			if err != nil {
				return usage("%v", err)
			}
			l, err := soak.LoadLKG(dir)
			if err != nil {
				return err
			}
			if l == nil {
				return usage("no last_known_good recorded for PR %d (gship lkg record --pr %d)", pr, pr)
			}
			return e.emit(c.OutOrStdout(), l, func(w io.Writer) {
				fmt.Fprintf(w, "last_known_good for PR %d, recorded %s\n", pr, l.RecordedAt.Format(time.RFC3339))
				printReadings(w, l.Readings, nil)
			})
		},
	}
	c.PersistentFlags().StringVar(&prFlag, "pr", "", "PR number or URL (default: this branch's PR)")
	c.AddCommand(rec, show)
	return c
}

func newSoakCmd(e *env) *cobra.Command {
	c := &cobra.Command{Use: "soak", Short: "Gate 5: re-validate every soak.every until soak.total has passed"}
	prep := func(c *cobra.Command, arg string) (*app.App, int, string, error) {
		a, err := e.get()
		if err != nil {
			return nil, 0, "", err
		}
		pr, err := e.pr(a, arg)
		if err != nil {
			return nil, 0, "", err
		}
		dir, err := a.StateDir(ctx(c), pr)
		if err != nil {
			return nil, 0, "", usage("%v", err)
		}
		return a, pr, dir, nil
	}
	start := &cobra.Command{
		Use: "start <PR>", Short: "Take the first reading (the soak's baseline)", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, pr, dir, err := prep(c, args[0])
			if err != nil {
				return err
			}
			s, err := soak.Start(ctx(c), a, pr, dir)
			if s == nil {
				return usage("%v", err)
			}
			sc := soak.Status(s, a.Now())
			if eerr := e.emit(c.OutOrStdout(), struct {
				*soak.State
				Schedule soak.Schedule `json:"schedule"`
			}{s, sc}, func(w io.Writer) {
				fmt.Fprintf(w, "soak started for PR %d: every %s for %s\n", pr, s.Every.D(), s.Total.D())
				printReadings(w, s.First, nil)
				fmt.Fprintln(w, sc.Message)
			}); eerr != nil {
				return eerr
			}
			if errors.Is(err, soak.ErrDrift) {
				return fmt.Errorf("%w: first reading failed: restore last_known_good", ErrDrift)
			}
			return err
		},
	}
	tick := &cobra.Command{
		Use: "tick <PR>", Short: "Re-read, compare with the first reading and last_known_good; exit 3 on a difference", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, pr, dir, err := prep(c, args[0])
			if err != nil {
				return err
			}
			s, t, err := soak.Do(ctx(c), a, pr, dir)
			if s == nil || (t == nil && err != nil) {
				return usage("%v", err)
			}
			sc := soak.Status(s, a.Now())
			if eerr := e.emit(c.OutOrStdout(), struct {
				Tick     *soak.Tick    `json:"tick"`
				Schedule soak.Schedule `json:"schedule"`
			}{t, sc}, func(w io.Writer) {
				fmt.Fprintf(w, "soak tick %d/%d for PR %d at %s\n", sc.TicksDone, sc.TicksWanted, pr, t.At.Format(time.RFC3339))
				printReadings(w, t.Readings, t.VsLKG)
				for _, d := range t.Diffs {
					fmt.Fprintf(w, "  DIFF %s: %s (was %q, now %q)\n", d.Name, d.Reason, d.Was, d.Now)
				}
				fmt.Fprintln(w, sc.Message)
			}); eerr != nil {
				return eerr
			}
			if errors.Is(err, soak.ErrDrift) {
				var names []string
				for _, d := range t.Diffs {
					names = append(names, d.Name)
				}
				return fmt.Errorf("%w: %s: restore last_known_good", ErrDrift, strings.Join(names, ", "))
			}
			return err
		},
	}
	status := &cobra.Command{
		Use: "status <PR>", Short: "Show the schedule (delay_seconds for ScheduleWakeup)", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, pr, dir, err := prep(c, args[0])
			if err != nil {
				return err
			}
			s, err := soak.Load(dir)
			if err != nil {
				return err
			}
			if s == nil {
				return usage("no soak started for PR %d", pr)
			}
			sc := soak.Status(s, a.Now())
			return e.emit(c.OutOrStdout(), sc, func(w io.Writer) {
				fmt.Fprintf(w, "PR %d soak %s: started %s, every %s, total %s, %d/%d re-checks\n%s\n",
					pr, sc.Status, sc.StartedAt.Format(time.RFC3339), sc.Every, sc.Total, sc.TicksDone, sc.TicksWanted, sc.Message)
			})
		},
	}
	c.AddCommand(start, tick, status)
	return c
}

func newRecordCmd(e *env) *cobra.Command {
	c := &cobra.Command{Use: "record", Short: "Failure records (attempt-N/) and the proof the failing check now passes"}
	var gate, fix, event string
	var checks []string
	var noRead bool
	var attempt int
	prep := func(c *cobra.Command, arg string) (*app.App, int, string, error) {
		a, err := e.get()
		if err != nil {
			return nil, 0, "", err
		}
		pr, err := e.pr(a, arg)
		if err != nil {
			return nil, 0, "", err
		}
		dir, err := a.StateDir(ctx(c), pr)
		if err != nil {
			return nil, 0, "", usage("%v", err)
		}
		return a, pr, dir, nil
	}
	fail := &cobra.Command{
		Use:   "fail <PR> --gate G",
		Short: "Write attempt-N/: failing gate, raw log (stdin), good vs failing readings, fix diff, timestamps",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if gate == "" {
				return usage("--gate is required")
			}
			a, pr, dir, err := prep(c, args[0])
			if err != nil {
				return err
			}
			raw := ""
			if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice == 0 {
				b, _ := io.ReadAll(c.InOrStdin())
				raw = string(b)
			}
			at, rdir, err := record.Fail(ctx(c), a, pr, dir, record.Options{Gate: gate, Checks: splitList(checks), RawLog: raw, Fix: fix, NoRead: noRead})
			if at == nil {
				return usage("%v", err)
			}
			if eerr := e.emit(c.OutOrStdout(), at, func(w io.Writer) {
				fmt.Fprintf(w, "attempt %d recorded in %s (gate %s; failing checks: %s)\n", at.N, relOrAbs(a.Root, rdir), at.Gate, strings.Join(at.Checks, ", "))
			}); eerr != nil {
				return eerr
			}
			if errors.Is(err, record.ErrRetries) {
				return fmt.Errorf("%w: %v", ErrFail, err)
			}
			return err
		},
	}
	fail.Flags().StringVar(&gate, "gate", "", "the gate that failed")
	fail.Flags().StringSliceVar(&checks, "check", nil, "the failing check (signal) name(s); default: the signals failing now")
	fail.Flags().StringVar(&fix, "fix", "", "a patch file, or a path whose diff against origin/main is the fix")
	fail.Flags().BoolVar(&noRead, "no-read", false, "do not take a failing reading now")
	check := &cobra.Command{
		Use:   "check <PR>",
		Short: "Prove the original failing check passes at every soak tick since the failure (exit 3 if it still fails, 1 if not proven yet)",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, pr, dir, err := prep(c, args[0])
			if err != nil {
				return err
			}
			p, err := record.Check(ctx(c), a, pr, dir)
			if err != nil {
				return usage("%v", err)
			}
			if err := e.emit(c.OutOrStdout(), p, func(w io.Writer) {
				fmt.Fprintf(w, "PR %d attempt %d: %s (%s)\n", pr, p.Attempt, p.Status, strings.Join(p.Checks, ", "))
				for _, l := range p.Lines {
					fmt.Fprintf(w, "  %s\n", l)
				}
			}); err != nil {
				return err
			}
			switch p.Status {
			case "proven":
				return nil
			case "failing":
				return fmt.Errorf("%w: the original failing check still fails", ErrDrift)
			default:
				return fmt.Errorf("%w: not proven yet (%s)", ErrFail, p.Status)
			}
		},
	}
	stamp := &cobra.Command{
		Use:   "stamp <PR> --event restored|fixed|reshipped",
		Short: "Add a timestamp to an attempt",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, pr, _, err := prep(c, args[0])
			if err != nil {
				return err
			}
			at, err := record.Stamp(ctx(c), a, pr, attempt, event)
			if err != nil {
				return usage("%v", err)
			}
			return e.emit(c.OutOrStdout(), at, func(w io.Writer) {
				fmt.Fprintf(w, "attempt %d: %s at %s\n", at.N, event, at.Times[event].Format(time.RFC3339))
			})
		},
	}
	stamp.Flags().StringVar(&event, "event", "", "restored | fixed | reshipped")
	stamp.Flags().IntVar(&attempt, "attempt", 0, "attempt number (default: the latest)")
	c.AddCommand(fail, check, stamp)
	return c
}

func newProvidersCmd(e *env) *cobra.Command {
	c := &cobra.Command{Use: "providers", Short: "Second-review providers"}
	pick := &cobra.Command{
		Use:   "pick --author <family>",
		Short: "Print the first usable provider not in the author's family, and the fallback order",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			a, err := e.get()
			if err != nil {
				return err
			}
			p := providers.Choose(a.Cfg.Review.Second.Providers, review.AuthorFamily(a.Cfg, e.g.Author), a.LookPath)
			if err := e.emit(c.OutOrStdout(), p, func(w io.Writer) {
				fmt.Fprintf(w, "author family: %s\nchosen: %s\norder:\n", p.Author, firstOf(p.Chosen, "(none usable)"))
				for i, cand := range p.Order {
					mark := "skip"
					if cand.Usable {
						mark = "ok  "
					}
					fmt.Fprintf(w, "  %d. %s %-6s %-8s %s\n", i+1, mark, cand.Name, cand.Family, cand.Reason)
				}
			}); err != nil {
				return err
			}
			if p.Chosen == "" {
				return fmt.Errorf("%w: no second-review provider is usable: the second review is a blocker", ErrFail)
			}
			return nil
		},
	}
	c.AddCommand(pick)
	return c
}
