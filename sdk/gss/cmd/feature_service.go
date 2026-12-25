package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/approval"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/config"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/errors"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/feature"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/gh"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/git"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/hookguard"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/identity"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/mode"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/registry"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/repo"
	wtgit "github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/worktree/git"
)

// newFeatureService builds the fully-wired feature.Service from config + the
// resolved repo: the system git/gh runners, the git worktree backend bound to
// the repo, the registry store, the approval verifier, and the user-resolution
// sources. Shared by every gss feature leaf that mutates worktrees (start,
// worker add, checkpoint, …). Read-only `list` uses newRegistryStore instead,
// so it never needs origin/NWO resolution.
func newFeatureService() (*feature.Service, error) {
	cfg, err := config.Load(config.Options{})
	if err != nil {
		return nil, err
	}
	repoPath := getRepoPath()
	// Every push a feature verb makes (checkpoint, rebase, restack, merged …)
	// goes through the hooks-override guard (hookguard): a worker whose repo
	// sets its own core.hooksPath, switching off the global privacy hooks, is
	// refused before anything leaves the machine.
	sys := git.NewSystemRunner()
	runner := hookguard.Runner{Inner: sys}
	// Scope gh to --repo: it derives the target repository from its working
	// directory, so an unscoped client resolves and mutates whatever repo
	// the shell is sitting in. That is how `gss -r <dotfiles> feature start`
	// run from another checkout registered the feature under that other
	// repo, with its base commit, and still reported success.
	ghc := ghClientFor(cfg, repoPath, sys)
	regDir := expandHome(cfg.Paths.RegistryDir)

	nwo, err := repo.NewResolverInDir(ghc, runner, repo.NewCache(regDir), repoPath).Resolve(context.Background(), "")
	if err != nil {
		return nil, err
	}

	home, _ := os.UserHomeDir()
	tokenPath := filepath.Join(home, ".config", "gss", "approval.token")

	return &feature.Service{
		Store:        registry.NewStore(filepath.Join(regDir, "registry.json")),
		Backend:      wtgit.NewBackend(repoPath, runner),
		Git:          runner,
		GH:           ghc,
		Approval:     hookguard.Approver{Inner: approval.NewVerifier(tokenPath, sys), Git: sys},
		Clock:        config.SystemClock{},
		WorktreeRoot: expandHome(cfg.Paths.WorktreeRoot),
		NWO:          nwo.String(),
		RepoPath:     repoPath,
		BranchPrefix: "feature",
		Provenance:   provenanceHere(),
		UserSources: identity.UserSources{
			Configured: cfg.Defaults.User,
			// GHLogin is intentionally nil: GitHub refuses "who am I" to a
			// GitHub App, so nothing asks; without a configured user, git
			// email → $USER decide.
			GitEmail: func() (string, error) {
				out, err := runner.Run(context.Background(), "-C", repoPath, "config", "user.email")
				return strings.TrimSpace(string(out)), err
			},
			Getenv: os.Getenv,
		},
	}, nil
}

// newGHClient is the gh client for --repo on the configured host, for the
// commands that need no feature.Service.
func newGHClient() (*gh.SystemClient, error) {
	cfg, err := config.Load(config.Options{})
	if err != nil {
		return nil, err
	}
	return ghClientFor(cfg, getRepoPath(), git.NewSystemRunner()), nil
}

// ghClientFor applies github.host only to a repository whose origin is on that
// host. The setting is for the whole machine, and gh refuses a checkout that
// has no remote on GH_HOST; elsewhere gh decides, as it does without the
// setting.
func ghClientFor(cfg config.Config, path string, g git.Runner) *gh.SystemClient {
	c := gh.NewSystemClientInDir(path)
	if cfg.GitHub.Host == "" {
		return c
	}
	// The address git uses, then the one written down: an insteadOf rule may
	// point the first at a local copy.
	for _, args := range [][]string{{"remote", "get-url", "origin"}, {"config", "--get", "remote.origin.url"}} {
		out, err := g.Run(context.Background(), "-C", append([]string{path}, args...)...)
		if err != nil {
			continue
		}
		if h := repo.RemoteHost(string(out)); h != "" {
			if strings.EqualFold(h, cfg.GitHub.Host) || (repo.OverSSH(string(out)) && strings.EqualFold(sshHost(h), cfg.GitHub.Host)) {
				return c.OnHost(cfg.GitHub.Host)
			}
			return c
		}
	}
	return c
}

// sshHost is the real host behind an ssh alias, as gh finds it: from the
// user's ssh config, with GitHub's port-443 name counted as github.com.
func sshHost(alias string) string {
	if strings.HasPrefix(alias, "-") {
		return alias
	}
	host := alias
	if out, err := exec.Command("ssh", "-G", alias).Output(); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			if h, ok := strings.CutPrefix(l, "hostname "); ok {
				host = strings.TrimSpace(h)
				break
			}
		}
	}
	if strings.EqualFold(host, "ssh.github.com") {
		return "github.com"
	}
	return host
}

// newRegistryStore builds just the registry Store from config — the minimal
// dependency for read-only feature commands (list), avoiding origin/NWO
// resolution that those commands don't need.
func newRegistryStore() (*registry.Store, error) {
	cfg, err := config.Load(config.Options{})
	if err != nil {
		return nil, err
	}
	return registry.NewStore(filepath.Join(expandHome(cfg.Paths.RegistryDir), "registry.json")), nil
}

// fail prints err to stderr and exits with its mapped gss exit code — the
// shared error path for the feature leaves (mirrors cmd/push.go).
func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(errors.ExitCode(err))
}

// currentWorkerRef resolves the worker_ref of the worktree containing cwd
// (the per-worker default for checkpoint/pr/rebase). Returns ErrWrongMode if
// cwd is not inside a registered worker worktree.
//
// dotfiles#336: a bare ErrWrongMode is the SAME message used for "you ran a
// classic verb inside a worker worktree" — an unrelated case — so when cwd
// is actually a former worker root whose registry row went missing (a
// surviving WORKER.md is conclusive proof of that, since only `gss feature
// done` ever removes it, deliberately, alongside the row), the error names
// the missing row and the recovery command instead of reusing that
// misleading text verbatim.
func currentWorkerRef() (string, error) {
	reg, _ := loadRegistry()
	cwd, _ := os.Getwd()
	ref, ok := mode.IsInWorker(cwd, reg)
	if !ok {
		if root, found := feature.FindOrphanedWorkerMD(cwd); found {
			return "", fmt.Errorf("%w: %s looks like a gss worker worktree (found %s) but has no matching registry row — likely dropped by a cross-repo `audit --repair` run (dotfiles#336) or a lost-update race. `audit --repair` cannot recreate a missing row (it only ever drops one), so recover with `gss feature worker add --feature <name> --purpose <purpose> --description \"...\"` run against this directory",
				errors.ErrWrongMode, root, feature.WorkerMetaPath(root))
		}
		return "", errors.ErrWrongMode
	}
	return ref, nil
}
