package gh

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnHost(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"${GH_HOST-unset}\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_HOST", "from.env")
	base := &SystemClient{exec: &systemExec{bin: bin}}
	for host, want := range map[string]string{"": "from.env", "ghe.example": "ghe.example"} {
		out, err := base.OnHost(host).exec.Run(context.Background(), "x")
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("OnHost(%q): GH_HOST = %q (%v), want %q", host, out, err, want)
		}
	}
	if base.OnHost("") != base {
		t.Error("no host must change nothing")
	}
}
