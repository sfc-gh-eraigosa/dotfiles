package cmd

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/ledger"
)

func newRunCmd(e *env) *cobra.Command {
	c := &cobra.Command{Use: "run", Short: "The run ledger: start a run, note each unit's start and end"}
	var stage, owner, state, note, next, blocker, pr string
	var stages []string
	var unblock bool
	var u usageFlags
	led := func() (ledger.Ledger, error) {
		a, err := e.get()
		if err != nil {
			return ledger.Ledger{}, err
		}
		return ledger.Ledger{Dir: a.RunsDir(), Now: a.Now}, nil
	}
	start := &cobra.Command{
		Use:   "start <goal-or-PR>",
		Short: "Create .gship/runs/<id>/ (the eight stages, or --stages) and print the id",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			l, err := led()
			if err != nil {
				return err
			}
			r, err := l.Start(args[0], splitList(stages), stage, owner)
			if err != nil {
				return usage("%v", err)
			}
			return e.emit(c.OutOrStdout(), r, func(w io.Writer) { fmt.Fprintln(w, r.ID) })
		},
	}
	start.Flags().StringSliceVar(&stages, "stages", nil, "stage list (default: "+strings.Join(ledger.Stages, ",")+")")
	start.Flags().StringVar(&stage, "stage", "", "mark this stage running now")
	start.Flags().StringVar(&owner, "owner", "", "who is running it")

	update := &cobra.Command{
		Use:   "update <id> --stage S [--state …] [--note …]",
		Short: "Append one event and update the stage (safe for parallel sub-agents)",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			l, err := led()
			if err != nil {
				return err
			}
			ev := u.event()
			ev.Stage, ev.State, ev.Owner, ev.Note, ev.Next, ev.Blocker, ev.Unblock, ev.PR = stage, state, owner, note, next, blocker, unblock, pr
			if ev.Stage == "" && ev.Next == "" && ev.Blocker == "" && !ev.Unblock && ev.PR == "" {
				return usage("nothing to record: pass --stage, --next, --blocker, --unblock or --pr")
			}
			r, err := l.Update(args[0], ev)
			if err != nil {
				return usage("%v", err)
			}
			return e.emit(c.OutOrStdout(), r, func(w io.Writer) {
				fmt.Fprintf(w, "%s %s %s\n", r.ID, firstOf(stage, "-"), firstOf(state, "noted"))
			})
		},
	}
	update.Flags().StringVar(&stage, "stage", "", "stage name")
	update.Flags().StringVar(&state, "state", "", strings.Join(ledger.States, " | "))
	update.Flags().StringVar(&owner, "owner", "", "agent id or name")
	update.Flags().StringVar(&note, "note", "", "one line")
	update.Flags().StringVar(&next, "next", "", "the run's next action")
	update.Flags().StringVar(&blocker, "blocker", "", "what a human must do")
	update.Flags().BoolVar(&unblock, "unblock", false, "clear the run's blockers")
	update.Flags().StringVar(&pr, "pr", "", "a PR URL this run produced")
	update.Flags().Int64Var(&u.tokensIn, "tokens-in", 0, "input tokens the harness reported")
	update.Flags().Int64Var(&u.tokensOut, "tokens-out", 0, "output tokens")
	update.Flags().StringVar(&u.model, "model", "", "model that did the work")
	update.Flags().Float64Var(&u.usd, "usd", 0, "cost in USD")
	c.AddCommand(start, update)
	return c
}

func newStatusCmd(e *env) *cobra.Command {
	var all bool
	var since time.Duration
	c := &cobra.Command{
		Use:   "status [<id>] [--all] [--since 10m]",
		Short: "Compact run status: stage, state, who, elapsed, last note; what is happening; what needs a human",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, err := e.get()
			if err != nil {
				return err
			}
			l := ledger.Ledger{Dir: a.RunsDir(), Now: a.Now}
			ids := []string{}
			switch {
			case all:
				ids = l.IDs()
			case len(args) == 1:
				ids = []string{args[0]}
			default:
				if id := l.Latest(); id != "" {
					ids = []string{id}
				}
			}
			if len(ids) == 0 {
				return usage("no runs under %s (gship run start <goal>)", relOrAbs(a.Root, a.RunsDir()))
			}
			var sts []*ledger.Status
			for _, id := range ids {
				st, err := l.Report(id, since)
				if err != nil {
					return usage("%v", err)
				}
				sts = append(sts, st)
			}
			var v any = sts
			if len(sts) == 1 && !all {
				v = sts[0]
			}
			return e.emit(c.OutOrStdout(), v, func(w io.Writer) {
				for i, st := range sts {
					if i > 0 {
						fmt.Fprintln(w)
					}
					printStatus(w, st, !all)
				}
			})
		},
	}
	c.Flags().BoolVar(&all, "all", false, "every run, one block each")
	c.Flags().DurationVar(&since, "since", 0, "also list events in this window (what a status tick posts)")
	return c
}

func printStatus(w io.Writer, st *ledger.Status, table bool) {
	fmt.Fprintf(w, "run %s: %s", st.ID, st.Goal)
	if len(st.PRs) > 0 {
		fmt.Fprintf(w, "  %s", strings.Join(st.PRs, " "))
	}
	fmt.Fprintln(w)
	if table {
		fmt.Fprintf(w, "  %-9s %-8s %-16s %-9s %s\n", "STAGE", "STATE", "WHO", "ELAPSED", "LAST NOTE")
		for _, r := range st.Rows {
			fmt.Fprintf(w, "  %-9s %-8s %-16s %-9s %s\n", r.Stage, r.State, firstOf(r.Who, "-"), firstOf(r.Elapsed, "-"), r.Note)
		}
	}
	fmt.Fprintf(w, "  now: %s\n  needs a human: %s\n", st.Now, st.NeedsHuman)
	if st.Changed != nil {
		if !*st.Changed {
			fmt.Fprintf(w, "  no change in the last %s\n", st.Since)
		}
		for _, ev := range st.Recent {
			fmt.Fprintf(w, "  %s %s %s %s\n", ev.At.Format("15:04:05"), firstOf(ev.Stage, "-"), firstOf(ev.State, "note"), firstOf(ev.Note, firstOf(ev.Blocker, ev.Next)))
		}
	}
}

func newCostCmd(e *env) *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:   "cost [<id>] [--all]",
		Short: "Spend per stage and per model, against budget:, with tuning suggestions from .gship history",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, err := e.get()
			if err != nil {
				return err
			}
			l := ledger.Ledger{Dir: a.RunsDir(), Now: a.Now}
			var ids []string
			switch {
			case all:
				ids = l.IDs()
			case len(args) == 1:
				ids = args
			default:
				if id := l.Latest(); id != "" {
					ids = []string{id}
				}
			}
			if len(ids) == 0 {
				return usage("no runs under %s", relOrAbs(a.Root, a.RunsDir()))
			}
			b := a.Cfg.Budget
			cost, err := l.CostOf(ids, ledger.Budget{USD: b.USD, Tokens: b.Tokens, Warn: float64(b.Warn), Stop: float64(b.Stop)})
			if cost == nil {
				return usage("%v", err)
			}
			if eerr := e.emit(c.OutOrStdout(), cost, func(w io.Writer) { printCost(w, cost) }); eerr != nil {
				return eerr
			}
			if errors.Is(err, ledger.ErrBudget) {
				return fmt.Errorf("%w: %v", ErrFail, err)
			}
			return err
		},
	}
	c.Flags().BoolVar(&all, "all", false, "aggregate every run")
	return c
}

func printCost(w io.Writer, c *ledger.Cost) {
	fmt.Fprintf(w, "runs: %s\n", strings.Join(c.Runs, ", "))
	fmt.Fprintf(w, "total: $%.2f, %d tokens in, %d out, %d reported calls\n", c.Total.USD, c.Total.TokensIn, c.Total.TokensOut, c.Total.Calls)
	if c.Budget != nil {
		fmt.Fprintf(w, "budget: %.0f%% of the %s cap: %s\n", c.Budget.Used*100, c.Budget.By, c.Budget.Status)
	}
	section := func(title string, m map[string]ledger.Spend) {
		if len(m) == 0 {
			return
		}
		fmt.Fprintf(w, "%s:\n", title)
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			s := m[k]
			fmt.Fprintf(w, "  %-14s $%7.2f  %9d in  %9d out  %3d calls\n", k, s.USD, s.TokensIn, s.TokensOut, s.Calls)
		}
	}
	section("per stage", c.PerStage)
	section("per model", c.PerModel)
	fmt.Fprintln(w, "tuning (suggestions only, from .gship history):")
	if len(c.Tuning) == 0 {
		fmt.Fprintln(w, "  not enough history yet (a suggestion needs two finished runs of a stage)")
	}
	for _, t := range c.Tuning {
		fmt.Fprintf(w, "  - %s\n", t)
	}
}
