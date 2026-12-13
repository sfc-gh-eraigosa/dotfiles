package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/app"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/ledger"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/merge"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/review"
)

type usageFlags struct {
	run       string
	tokensIn  int64
	tokensOut int64
	model     string
	usd       float64
}

func (u *usageFlags) add(c *cobra.Command) {
	c.Flags().StringVar(&u.run, "run", "", "run ledger id to note this in")
	c.Flags().Int64Var(&u.tokensIn, "tokens-in", 0, "input tokens the harness reported")
	c.Flags().Int64Var(&u.tokensOut, "tokens-out", 0, "output tokens the harness reported")
	c.Flags().StringVar(&u.model, "model", "", "model that did the work")
	c.Flags().Float64Var(&u.usd, "usd", 0, "cost the harness reported, in USD")
}

func (u *usageFlags) event() ledger.Event {
	return ledger.Event{TokensIn: u.tokensIn, TokensOut: u.tokensOut, Model: u.model, USD: u.usd}
}

func newReviewCmd(e *env) *cobra.Command {
	c := &cobra.Command{Use: "review", Short: "Conduct and record the native and second reviews"}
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
	var stage, provider string
	var wait bool
	var u usageFlags
	run := &cobra.Command{
		Use:   "run <PR> --stage native|second",
		Short: "Run a review (in the background unless --wait) and write its record",
		Long: `native: the author's family with a thinking model runs the code-review skill
headless (review.native.run, default "claude -p --model <model>"; model and
effort from models.native-review). second: the first usable provider from
gship providers pick runs review.second's command (over ssh when it has a
host) on the diff split into prompts under max_prompt_kb, parallel parts,
each answering a JSON verdict {verdict, concerns[]}. A provider that fails
falls to the next; the author's family is never used. A skill provider is
handed back (status needs-skill) to run, then gship review ingest.
Without --wait the run detaches; poll gship review status <PR>.`,
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, pr, dir, err := prep(c, args[0])
			if err != nil {
				return err
			}
			if stage != review.Native && stage != review.Second {
				return usage("--stage must be native or second")
			}
			if !wait {
				if err := review.MarkRunning(a, pr, dir, stage, 0); err != nil {
					return err
				}
				logPath := filepath.Join(dir, "review-"+stage+".log")
				// The child runs where this command ran, so it finds the same
				// config and relative paths; it writes its own running record
				// (with its PID) as it starts.
				wd, err := os.Getwd()
				if err != nil {
					wd = a.Root
				}
				pid, err := review.Detach(a.Self, childArgs(os.Args[1:]), wd, logPath)
				if err != nil {
					_ = review.MarkFailed(a, pr, dir, stage, "could not start the background run: "+err.Error())
					return err
				}
				out := map[string]any{"pr": pr, "stage": stage, "status": "running", "pid": pid, "log": relOrAbs(a.Root, logPath)}
				return e.emit(c.OutOrStdout(), out, func(w io.Writer) {
					fmt.Fprintf(w, "%s review of PR %d started in the background (pid %d)\nlog: %s\npoll: gship review status %d\n", stage, pr, pid, relOrAbs(a.Root, logPath), pr)
				})
			}
			rec, err := review.Run(ctx(c), a, pr, dir, review.Options{Stage: stage, Provider: provider, Author: e.g.Author, PID: os.Getpid()})
			if rec != nil && (u.tokensIn+u.tokensOut > 0 || u.usd > 0) {
				rec.TokensIn, rec.TokensOut, rec.USD = u.tokensIn, u.tokensOut, u.usd
				_ = review.Save(dir, rec, a.Cfg)
			}
			if rec != nil && u.run != "" {
				ev := u.event()
				ev.Stage, ev.Note = "review", rec.BodyLine
				if rec.Status == review.Failed || rec.Status == review.Blocked {
					ev.State = "failed"
				}
				_, _ = ledger.Ledger{Dir: a.RunsDir(), Now: a.Now}.Update(u.run, ev)
			}
			if rec == nil {
				return usage("%v", err)
			}
			if eerr := e.emit(c.OutOrStdout(), rec, func(w io.Writer) { printReview(w, rec, dir, a) }); eerr != nil {
				return eerr
			}
			if err != nil {
				return fmt.Errorf("%w: %v", ErrFail, err)
			}
			return nil
		},
	}
	run.Flags().StringVar(&stage, "stage", "", "native | second")
	run.Flags().StringVar(&provider, "provider", "", "force one second-review provider by name")
	run.Flags().BoolVar(&wait, "wait", false, "run in the foreground and wait for the verdict")
	u.add(run)

	status := &cobra.Command{
		Use: "status <PR>", Short: "Show both review records, the policy, and the PR body lines", Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, pr, dir, err := prep(c, args[0])
			if err != nil {
				return err
			}
			nat, err1 := review.Load(dir, review.Native)
			sec, err2 := review.Load(dir, review.Second)
			if err := errors.Join(err1, err2); err != nil {
				return err
			}
			for _, r := range []*review.Record{nat, sec} {
				if r != nil && r.Status == review.Running && r.PID > 0 && !review.Alive(r.PID) {
					r.Status, r.BodyLine = "died", r.Stage+" review process "+fmt.Sprint(r.PID)+" is gone; run it again"
				}
			}
			g := review.Gate(a.Cfg, nat, sec, e.g.Author, review.HeadSHA(ctx(c), a, pr))
			out := map[string]any{"pr": pr, "native": nat, "second": sec, "second_mode": a.Cfg.Review.Second.Mode, "gate": g}
			return e.emit(c.OutOrStdout(), out, func(w io.Writer) {
				fmt.Fprintf(w, "PR %d reviews (second review policy: %s)\n", pr, a.Cfg.Review.Second.Mode)
				for _, l := range g.Lines {
					fmt.Fprintf(w, "  %s\n", l)
				}
				verdict := "reviews gate: pass"
				if !g.OK {
					verdict = "reviews gate: fail"
				}
				fmt.Fprintln(w, verdict)
			})
		},
	}

	var fixed, rejected int
	var tStage, sStage, iStage string
	var note string
	triage := &cobra.Command{
		Use:   "triage <PR> --stage S --fixed N --rejected M [--note why]",
		Short: "Record what was done with each concern (every concern fixed or rejected)",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, pr, dir, err := prep(c, args[0])
			if err != nil {
				return err
			}
			rec, err := review.Triage(ctx(c), a, pr, dir, tStage, fixed, rejected, note)
			if err != nil {
				return usage("%v", err)
			}
			return e.emit(c.OutOrStdout(), rec, func(w io.Writer) { fmt.Fprintln(w, rec.BodyLine) })
		},
	}
	triage.Flags().StringVar(&tStage, "stage", "second", "native | second")
	triage.Flags().IntVar(&fixed, "fixed", 0, "concerns fixed")
	triage.Flags().IntVar(&rejected, "rejected", 0, "concerns rejected")
	triage.Flags().StringVar(&note, "note", "", "why the rejected ones were rejected")

	var reason, byUser string
	skip := &cobra.Command{
		Use:   "skip <PR> --stage second --reason R --by-user WHO",
		Short: "Record a per-PR skip of the second review that the user asked for (never the native review)",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, pr, dir, err := prep(c, args[0])
			if err != nil {
				return err
			}
			rec, err := review.Skip(a, pr, dir, sStage, reason, byUser)
			if err != nil {
				return usage("%v", err)
			}
			return e.emit(c.OutOrStdout(), rec, func(w io.Writer) { fmt.Fprintln(w, rec.BodyLine) })
		},
	}
	skip.Flags().StringVar(&sStage, "stage", "second", "second (the native review cannot be skipped)")
	skip.Flags().StringVar(&reason, "reason", "", "why")
	skip.Flags().StringVar(&byUser, "by-user", "", "who asked, in their words")

	var family string
	var files []string
	ingest := &cobra.Command{
		Use:   "ingest <PR> --stage S --provider P --family F --file OUT...",
		Short: "Record a review run outside gship (a skill provider) from its output files",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, pr, dir, err := prep(c, args[0])
			if err != nil {
				return err
			}
			if provider == "" || family == "" || len(files) == 0 {
				return usage("--provider, --family and --file are required")
			}
			rec, err := review.Ingest(ctx(c), a, pr, dir, iStage, provider, family, e.g.Author, files)
			if rec == nil {
				return usage("%v", err)
			}
			if eerr := e.emit(c.OutOrStdout(), rec, func(w io.Writer) { printReview(w, rec, dir, a) }); eerr != nil {
				return eerr
			}
			if err != nil {
				return fmt.Errorf("%w: %v", ErrFail, err)
			}
			return nil
		},
	}
	ingest.Flags().StringVar(&iStage, "stage", "second", "native | second")
	ingest.Flags().StringVar(&provider, "provider", "", "provider name")
	ingest.Flags().StringVar(&family, "family", "", "provider family")
	ingest.Flags().StringArrayVar(&files, "file", nil, "raw output file(s), one per part")

	c.AddCommand(run, status, triage, skip, ingest)
	return c
}

// childArgs is this command's arguments plus --wait, placed before a "--"
// so it stays a flag.
func childArgs(args []string) []string {
	out := make([]string, 0, len(args)+1)
	for i, x := range args {
		if x == "--" {
			out = append(out, "--wait")
			return append(out, args[i:]...)
		}
		out = append(out, x)
	}
	return append(out, "--wait")
}

func printReview(w io.Writer, r *review.Record, dir string, a *app.App) {
	fmt.Fprintf(w, "%s review of PR %d: %s", r.Stage, r.PR, r.Status)
	if r.Verdict != "" {
		fmt.Fprintf(w, " (verdict %s)", r.Verdict)
	}
	fmt.Fprintln(w)
	for _, at := range r.Attempts {
		fmt.Fprintf(w, "  provider %s (%s): %s\n", at.Provider, at.Family, at.Outcome)
	}
	for _, ch := range r.Chunks {
		fmt.Fprintf(w, "  part %d: %s, %d bytes, %d concerns, %.0fs, raw %s\n", ch.Index, ch.Status, ch.Bytes, ch.Concerns, ch.Seconds, ch.Raw)
	}
	for _, k := range r.Concerns {
		loc := k.File
		if k.Line > 0 {
			loc = fmt.Sprintf("%s:%d", k.File, k.Line)
		}
		fmt.Fprintf(w, "  - [%s] %s %s\n", firstOf(k.Severity, "?"), loc, k.Text)
	}
	fmt.Fprintf(w, "record: %s\nPR body line: %s\n", relOrAbs(a.Root, review.Path(dir, r.Stage)), r.BodyLine)
}

func newMergeCmd(e *env) *cobra.Command {
	var dry bool
	var byUser string
	c := &cobra.Command{
		Use:   "merge <PR> [--dry-run] [--by-user \"<the user's words>\"]",
		Short: "Check every pre-merge gate and rule and who is asking, then run the configured merge",
		Long: `Runs the reviews, ci, evidence, extra and rules gates, then checks merge.who
against the gh login. A person at a terminal with no agent variables merges
directly. Anyone else (an agent, a script) must pass the user's word for this
PR with --by-user; merge.who human-only refuses every agent. Then runs
merge.via: command (merge.command), queue (merge.command, else the label),
or gh (gh pr merge --<method>). --dry-run checks everything and runs nothing.`,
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
			out, err := merge.Merge(ctx(c), a, pr, merge.Options{ByUser: byUser, DryRun: dry, Author: e.g.Author})
			if out == nil {
				return usage("%v", err)
			}
			if eerr := e.emit(c.OutOrStdout(), out, func(w io.Writer) {
				printGates(w, out.Gates)
				fmt.Fprintln(w, "\nwho is merging:")
				for _, l := range out.Checks {
					fmt.Fprintf(w, "  %s\n", l)
				}
				if out.Command != "" {
					fmt.Fprintf(w, "merge command: %s\n", out.Command)
				}
				if out.Result != nil {
					fmt.Fprintf(w, "  exit %d: %s\n", out.Result.Exit, strings.ReplaceAll(out.Result.Summary, "\n", "\n  "))
				}
				fmt.Fprintf(w, "status: %s\n", out.Status)
			}); eerr != nil {
				return eerr
			}
			switch {
			case errors.Is(err, merge.ErrRefused):
				return fmt.Errorf("%w: %v", ErrUsage, err)
			case err != nil:
				return fmt.Errorf("%w: %v", ErrFail, err)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&dry, "dry-run", false, "check everything, merge nothing")
	c.Flags().StringVar(&byUser, "by-user", "", "the user's word for this PR (required for an agent)")
	return c
}
