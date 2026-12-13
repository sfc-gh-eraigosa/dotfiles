package cfginit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

func TestBuildAndWrite(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "CLAUDE.md"), []byte("Use gss feature workers.\n## Gotchas\n* one\n- two\n## Next\n- not a hazard\n/healthz\n"), 0o600)
	_ = os.WriteFile(filepath.Join(root, "Makefile"), []byte(".PHONY: x\nvet:\n\tgo vet\ncheck: vet\n"), 0o600)
	r, err := Build(root)
	if err != nil {
		t.Fatal(err)
	}
	if r.Source != "CLAUDE.md" || strings.Join(r.Keys, ",") != "profile,workers,checks,verify,hazards" {
		t.Fatal(r.Keys, r.Source)
	}
	if strings.Contains(r.Text, "not a hazard") || !strings.Contains(r.Text, "make vet") || !strings.Contains(r.Text, `"/healthz"`) {
		t.Fatal(r.Text)
	}
	if _, rep, err := shipit.Load([]byte(r.Text)); err != nil || len(rep.Findings) != 0 {
		t.Fatalf("starter must validate clean: %v %+v", err, rep.Findings)
	}
	if err := Write(r, false); err != nil {
		t.Fatal(err)
	}
	if err := Write(r, false); err == nil {
		t.Fatal("no overwrite without force")
	}
	if err := Write(r, true); err != nil {
		t.Fatal(err)
	}
	empty, _ := Build(t.TempDir())
	if empty.Source != "" || len(empty.Keys) != 1 {
		t.Fatal(empty)
	}
}
