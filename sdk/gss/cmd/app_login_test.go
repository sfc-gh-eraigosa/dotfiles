package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/feature"
)

// appGH is a gh that is logged in as a GitHub App: anything that asks who is
// logged in is refused, as GitHub does. It logs each call with its GH_HOST.
const appGH = `#!/bin/sh
echo "host=$GH_HOST $*" >>"$GH_LOG"
case "$1 $2" in
"auth "*|"api user"*) echo "Resource not accessible by integration (HTTP 403)" >&2; exit 1 ;;
"pr create") echo "https://github.com/octo/proj/pull/7" ;;
"pr view") echo '{"number":7,"state":"OPEN","isDraft":true,"body":""}' ;;
"pr list") echo '[]' ;;
esac
`

// A feature, its worker and its draft PR, with only an App's login and the
// account and host coming from the settings.
func TestFeatureWithAnAppLogin(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, bin, repo := filepath.Join(root, "home"), filepath.Join(root, "bin"), filepath.Join(root, "work")
	bare := filepath.Join(root, "octo", "proj.git")
	for _, d := range []string{home, bin, repo, bare} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(root, "gh.log")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(appGH), 0o755); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HOME": home, "PATH": bin + ":" + os.Getenv("PATH"), "GH_LOG": log, "GH_HOST": "elsewhere.example",
		"USER": "person", "GSS_DEFAULTS_USER": "My-App[bot]", "GSS_GITHUB_HOST": "github.com",
		"GIT_CONFIG_GLOBAL": filepath.Join(home, ".gitconfig"), "GIT_CONFIG_NOSYSTEM": "1",
		"GSS_WORKTREE_ROOT": "", "GSS_REGISTRY_DIR": "",
	} {
		t.Setenv(k, v)
	}
	gcGit(t, bare, "init", "--bare", "-b", "main")
	gcGit(t, repo, "init", "-b", "main")
	gcGit(t, repo, "config", "user.email", "nobody")
	gcGit(t, repo, "config", "user.name", "Person")
	// An https origin; git swaps in the local copy to talk to.
	gcGit(t, repo, "config", "url."+bare+".insteadOf", "https://github.com/octo/proj.git")
	gcGit(t, repo, "remote", "add", "origin", "https://github.com/octo/proj.git")
	gcGit(t, repo, "commit", "--allow-empty", "-m", "first")
	gcGit(t, repo, "push", "-u", "origin", "main")

	was := repoPath
	repoPath = repo
	t.Cleanup(func() { repoPath = was })
	ctx := context.Background()
	svc, err := newFeatureService()
	if err != nil {
		t.Fatal(err)
	}
	if svc.NWO != "octo/proj" {
		t.Fatalf("NWO = %q", svc.NWO)
	}
	if _, err := svc.Start(ctx, feature.StartOpts{Name: "auth"}); err != nil {
		t.Fatal(err)
	}
	w, err := svc.WorkerAdd(ctx, feature.WorkerAddOpts{Feature: "auth", Purpose: "api", Description: "an api"})
	if err != nil {
		t.Fatal(err)
	}
	if w.Ref.String() != "auth/my-app-bot/api" {
		t.Fatalf("worker = %s, want the configured account in it", w.Ref)
	}
	gcGit(t, w.Worktree, "commit", "--allow-empty", "-m", "work")
	res, err := svc.Checkpoint(ctx, feature.CheckpointOpts{WorkerRef: w.Ref.String()})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created || !strings.HasSuffix(res.PRURL, "/pull/7") {
		t.Fatalf("checkpoint = %+v", res)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.Contains(l, " auth ") || strings.Contains(l, " api user") {
			t.Errorf("asked who is logged in: %s", l)
		}
	}
	if !strings.Contains(string(b), "host=github.com pr create") || strings.Contains(string(b), "elsewhere") {
		t.Errorf("calls did not use the configured host:\n%s", b)
	}
}

func TestNewGHClientReportsABrokenConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "gss")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("nope: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newGHClient(); err == nil {
		t.Fatal("a config that can't be read was ignored")
	}
}

// github.host is one setting for the machine: a checkout on another host must
// keep working, because gh refuses a GH_HOST none of its remotes is on.
func TestConfiguredHostOnlyWhereOriginIsOnIt(t *testing.T) {
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "gh.log")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(appGH), 0o755); err != nil {
		t.Fatal(err)
	}
	ssh := "#!/bin/sh\nh=$2; [ $h = ghe-work ] && h=ghe.example\necho user x\necho hostname $h\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(ssh), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("GH_LOG", log)
	t.Setenv("GH_HOST", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GSS_GITHUB_HOST", "ghe.example")
	was := repoPath
	t.Cleanup(func() { repoPath = was })
	for origin, want := range map[string]string{
		"https://github.com/o/r.git":  "host= ",
		"https://ghe.example/o/r.git": "host=ghe.example ",
		"":                            "host= ", // gh may find another remote
		"/srv/mirror/r.git":           "host= ",
		"ghe-work:o/r.git":            "host=ghe.example ",
		"other-work:o/r.git":          "host= ",
		"https://ghe-work/o/r.git":    "host= ", // ssh's names mean nothing to https
	} {
		repoPath = t.TempDir()
		gcGit(t, repoPath, "init", "-b", "main")
		if origin != "" {
			gcGit(t, repoPath, "remote", "add", "origin", origin)
		}
		_ = os.Remove(log)
		c, err := newGHClient()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.PRView(context.Background(), 7); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(log); !strings.HasPrefix(string(b), want) {
			t.Errorf("origin %q: %q, want %q", origin, b, want)
		}
	}
}
