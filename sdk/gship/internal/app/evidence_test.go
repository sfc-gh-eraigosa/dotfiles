package app_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/testkit"
)

func TestEvidenceDir(t *testing.T) {
	ctx := context.Background()
	k := testkit.New(t, "validate:\n  evidence: demos/<date>-<slug>/evidence/\n")
	k.PRFiles(3, "x.go", "demos/2026-01-02-fix/evidence/a.txt")
	dir, vars, err := k.A.EvidenceDir(ctx, 3)
	if err != nil || dir != "demos/2026-01-02-fix/evidence/" || vars["slug"] != "fix" {
		t.Fatal(dir, vars, err)
	}
	sd, _ := k.A.StateDir(ctx, 3)
	if sd != filepath.Join(k.Root, "demos", "2026-01-02-fix", "evidence", ".gship", "3") {
		t.Fatal(sd)
	}
	// the PR has no evidence yet: fall back to this branch's local changes
	k.PRFiles(4, "x.go")
	k.On("git rev-parse --abbrev-ref origin/HEAD", "origin/main\n", 0)
	k.On("git diff --name-only origin/main...HEAD", "x.go\n", 0)
	k.On("git ls-files --others --exclude-standard", "demos/2026-01-03-new/evidence/b.txt\n", 0)
	if dir, _, err := k.A.EvidenceDir(ctx, 4); err != nil || dir != "demos/2026-01-03-new/evidence/" {
		t.Fatal(dir, err)
	}
	k.On("git ls-files --others --exclude-standard", "", 0)
	if _, _, err := k.A.EvidenceDir(ctx, 4); err == nil || !strings.Contains(err.Error(), "PR files") {
		t.Fatal(err)
	}
	k.A.Evidence = "out"
	if dir, _, _ := k.A.EvidenceDir(ctx, 4); dir != "out/" {
		t.Fatal(dir)
	}
	if !strings.HasSuffix(k.A.RunsDir(), filepath.Join(".gship", "runs")) {
		t.Fatal(k.A.RunsDir())
	}
}
