package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/brief"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/cfginit"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

func newConfigCmd(e *env) *cobra.Command {
	c := &cobra.Command{Use: "config", Short: "Validate or start a .shipit.yaml"}
	var file string
	check := &cobra.Command{
		Use:   "check",
		Short: "Validate the config: unknown keys reported, waivers refused (exit 2)",
		Long: `Finds .shipit.yaml or .claude/shipit.yaml from here up to the git root (or
--file), validates it against the schema, and resolves the profile preset.
Unknown keys are reported and ignored. A key that tries to waive the native
review, the user's word to merge, a hook, the gff gate or one of the five land
gates, revert: none, or retry.max above 2 is refused: exit 2, naming the key.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			path := firstOf(file, e.g.File)
			var cfg *shipit.Config
			var rep shipit.Report
			var err error
			if path != "" {
				cfg, rep, err = shipit.LoadFile(path)
			} else {
				wd, _ := os.Getwd()
				p, ferr := shipit.Find(wd)
				if ferr != nil {
					return usage("%v", ferr)
				}
				cfg, rep, err = shipit.LoadFile(p)
			}
			if err != nil {
				return usage("%v", err)
			}
			out := struct {
				shipit.Report
				OK       bool   `json:"ok"`
				Second   string `json:"review_second_mode"`
				Human    int    `json:"review_human_required"`
				MergeWho string `json:"merge_who"`
				MergeVia string `json:"merge_via"`
			}{rep, !rep.Blocking(), cfg.Review.Second.Mode, cfg.Review.Human.Required, cfg.Merge.Who, cfg.Merge.Via}
			if err := e.emit(c.OutOrStdout(), out, func(w io.Writer) {
				fmt.Fprintf(w, "config: %s (profile %s)\n", rep.Path, rep.Profile)
				fmt.Fprintf(w, "resolved: native review required; second review %s; %d human approvals; merge.who %s via %s\n",
					cfg.Review.Second.Mode, cfg.Review.Human.Required, cfg.Merge.Who, cfg.Merge.Via)
				for _, f := range rep.Findings {
					line := ""
					if f.Line > 0 {
						line = fmt.Sprintf(" (line %d)", f.Line)
					}
					fmt.Fprintf(w, "%-8s %s%s: %s\n", f.Kind, firstOf(f.Path, "-"), line, f.Message)
				}
				verdict := "OK"
				if rep.Blocking() {
					verdict = "REFUSED"
				}
				fmt.Fprintf(w, "%s: %d refused, %d invalid, %d unknown, %d warnings\n", verdict,
					rep.Count("refused"), rep.Count("invalid"), rep.Count("unknown"), rep.Count("warning"))
			}); err != nil {
				return err
			}
			if rep.Blocking() {
				var keys []string
				for _, f := range rep.Findings {
					if f.Kind == "refused" || f.Kind == "invalid" {
						keys = append(keys, firstOf(f.Path, "-"))
					}
				}
				return usage("config refused: %s", strings.Join(keys, ", "))
			}
			return nil
		},
	}
	check.Flags().StringVarP(&file, "file", "f", "", "config file to check")

	var force, stdout bool
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Write a starter .shipit.yaml from AGENTS.md and the Makefile (no questions)",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			wd, _ := os.Getwd()
			root, err := shipit.GitRoot(wd)
			if err != nil {
				return usage("%v", err)
			}
			r, err := cfginit.Build(root)
			if err != nil {
				return err
			}
			if stdout {
				_, err := io.WriteString(c.OutOrStdout(), r.Text)
				return err
			}
			if err := cfginit.Write(r, force); err != nil {
				return usage("%v", err)
			}
			return e.emit(c.OutOrStdout(), r, func(w io.Writer) {
				fmt.Fprintf(w, "wrote %s from %s (uncommitted)\nkeys: %s\n", r.Path, firstOf(r.Source, "nothing"), strings.Join(r.Keys, ", "))
			})
		},
	}
	initCmd.Flags().BoolVar(&force, "force", false, "overwrite an existing .shipit.yaml")
	initCmd.Flags().BoolVar(&stdout, "stdout", false, "print instead of writing")
	c.AddCommand(check, initCmd)
	return c
}

func newModelsCmd(e *env) *cobra.Command {
	return &cobra.Command{
		Use:   "models",
		Short: "Show the model per job in effect, next to the defaults",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			a, err := e.get()
			if err != nil {
				return err
			}
			rows := brief.Models(a.Cfg)
			return e.emit(c.OutOrStdout(), rows, func(w io.Writer) {
				fmt.Fprintf(w, "%-14s %-9s %-7s %-6s %-14s %s\n", "JOB", "MODEL", "EFFORT", "AGENTS", "DEFAULT", "FROM")
				for _, r := range rows {
					fmt.Fprintf(w, "%-14s %-9s %-7s %-6d %-14s %s\n", r.Job, r.Model, r.Effort, r.MaxAgents, r.Default, r.Source)
				}
			})
		},
	}
}

func newBriefCmd(e *env) *cobra.Command {
	var runID string
	c := &cobra.Command{
		Use:   "brief <stage>",
		Short: "Print the standard sub-agent brief for a stage",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			a, err := e.get()
			if err != nil {
				return err
			}
			text, err := brief.Text(a.Cfg, a.Rep, a.Root, args[0], runID)
			if err != nil {
				return usage("%v", err)
			}
			return e.emit(c.OutOrStdout(), map[string]string{"stage": args[0], "brief": text}, func(w io.Writer) {
				_, _ = io.WriteString(w, text)
			})
		},
	}
	c.Flags().StringVar(&runID, "run", "", "run id to put in the ledger lines")
	return c
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func relOrAbs(root, p string) string {
	if r, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return p
}
