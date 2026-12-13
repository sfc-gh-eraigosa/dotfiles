// Package cmd wires the gship verbs. NewRootCmd builds a fresh tree per call
// so tests can run many in one process with a fake App; exit codes are
// mapped only in main.go.
package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	applog "github.com/sfc-gh-eraigosa/dotfiles/sdk/libs/log"
	"github.com/spf13/cobra"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/app"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/version"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

// Sentinel errors main.go maps to exit codes.
var (
	ErrUsage = errors.New("usage")  // exit 2: bad flags, a refused config key, a refused request
	ErrFail  = errors.New("failed") // exit 1: a gate or rule failed
	ErrDrift = errors.New("drift")  // exit 3: a soak or proof signal differs: restore
)

// Globals are the persistent flags.
type Globals struct {
	JSON     bool
	Repo     string
	File     string
	Evidence string
	Author   string
}

// Factory builds the App for a command; tests inject one with fakes.
type Factory func(g *Globals) (*app.App, error)

// DefaultFactory builds a production App from the working directory.
func DefaultFactory(g *Globals) (*app.App, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	a, err := app.New(wd, g.Repo, g.File)
	if err != nil {
		return nil, err
	}
	a.Evidence = g.Evidence
	return a, nil
}

type env struct {
	g   *Globals
	mk  Factory
	app *app.App
}

func (e *env) get() (*app.App, error) {
	if e.app != nil {
		return e.app, nil
	}
	if e.g.Repo != "" && !shipit.ValidRepo(e.g.Repo) {
		return nil, usage("--repo %q is not a GitHub owner/name", e.g.Repo)
	}
	a, err := e.mk(e.g)
	if err != nil {
		return nil, err
	}
	if e.g.Evidence != "" {
		a.Evidence = e.g.Evidence
	}
	if e.g.Repo != "" && a.GH != nil {
		a.GH.Repo = e.g.Repo
	}
	e.app = a
	return a, nil
}

// pr parses a PR argument; a URL also sets the repo.
func (e *env) pr(a *app.App, s string) (int, error) {
	n, repo, err := app.ParsePR(s)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrUsage, err)
	}
	if repo != "" && e.g.Repo == "" && a.GH != nil {
		a.GH.Repo = repo
	}
	return n, nil
}

// emit writes JSON with --json, else the human form.
func (e *env) emit(w io.Writer, v any, human func(io.Writer)) error {
	if e.g.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(v)
	}
	human(w)
	return nil
}

// NewRootCmd returns the command tree using mk to build the App.
func NewRootCmd(mk Factory) *cobra.Command {
	if mk == nil {
		mk = DefaultFactory
	}
	e := &env{g: &Globals{}, mk: mk}
	root := &cobra.Command{
		Use:   "gship",
		Short: "The deterministic engine behind /shipit: config, reviews, gates, merge, soak, records, run ledger",
		Long: `gship does the mechanical half of /shipit so the skill keeps only judgment.
It validates .shipit.yaml, conducts and records the native and second
reviews, runs the land gates with the commands and output as evidence,
merges only when every rule holds (and, for an agent, on the user's word),
records last known good, runs the soak, writes failure records, and keeps a
run ledger that sub-agents update and the main session reads for status.

Exit codes: 0 ok · 1 a gate or rule failed · 2 usage or refused · 3 a soak or
proof signal differs (restore last known good).`,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(c *cobra.Command, _ []string) {
			applog.SetDefaultTool("gship")
			applog.Default().WithField("cmd", c.CommandPath()).Debug("run")
		},
		RunE: func(c *cobra.Command, _ []string) error { return c.Help() },
	}
	// A bad flag is a usage error (exit 2), on every subcommand.
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return fmt.Errorf("%w: %v", ErrUsage, err) })
	pf := root.PersistentFlags()
	pf.BoolVar(&e.g.JSON, "json", false, "print JSON on stdout")
	pf.StringVarP(&e.g.Repo, "repo", "R", "", "owner/name (default: the current directory's repo, or the PR URL's)")
	pf.StringVar(&e.g.File, "file", "", "config file (default: .shipit.yaml or .claude/shipit.yaml from here up to the git root)")
	pf.StringVar(&e.g.Evidence, "evidence", "", "evidence folder, relative to the repo root (default: resolved from the config and the PR's files)")
	pf.StringVar(&e.g.Author, "author", "", "the model family that wrote the code (default: review.native.family, anthropic)")
	root.AddCommand(
		&cobra.Command{Use: "version", Short: "Show version information", Run: func(c *cobra.Command, _ []string) {
			fmt.Fprintln(c.OutOrStdout(), version.String())
		}},
		newConfigCmd(e), newGatesCmd(e), newLKGCmd(e), newSoakCmd(e), newRecordCmd(e), newProvidersCmd(e),
		newReviewCmd(e), newMergeCmd(e), newRunCmd(e), newStatusCmd(e), newBriefCmd(e), newModelsCmd(e), newCostCmd(e),
	)
	return root
}

func ctx(c *cobra.Command) context.Context {
	if c.Context() != nil {
		return c.Context()
	}
	return context.Background()
}

func usage(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrUsage, fmt.Sprintf(f, a...)) }

func splitList(s []string) []string {
	var out []string
	for _, x := range s {
		for _, y := range strings.Split(x, ",") {
			if y = strings.TrimSpace(y); y != "" {
				out = append(out, y)
			}
		}
	}
	return out
}
