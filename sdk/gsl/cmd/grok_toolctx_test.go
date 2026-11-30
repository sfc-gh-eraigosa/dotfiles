package cmd

// Grok Build (xAI `grok`) host support.
//
// PROVENANCE of internal/payload/testdata/grok_doc.json — this is NOT a live
// capture. It is built field-for-field from the status-line payload table in
// the user guide grok 1.0.92 ships (~/.grok/docs/user-guide/25-status-line.md),
// because the capture host was not signed in (every grok subcommand but
// --version refuses to run signed out). Plan task 13 replaces it with a byte
// capture from a signed-in host, as agy_live.json was; until then it pins the
// DOCUMENTED shape. Spike evidence: docs/mbo/plans/grok-cli/evidence/spike/.
//
// Why an explicit GSL_TOOL=grok and not payload sniffing: grok's payload has no
// self-identifying `product` key (agy's does), and its fields overlap Claude's,
// so a populated grok payload is indistinguishable from Claude's. The grok
// shim (~/.grok/statusline.sh) therefore says which host it is.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gsl/internal/config"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gsl/internal/flags"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gsl/internal/payload"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gsl/internal/render"
)

func grokDocPayload(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "internal", "payload", "testdata", "grok_doc.json"))
	if err != nil {
		t.Fatalf("reading the grok payload fixture: %v", err)
	}
	return data
}

func TestDeriveToolCtx_GSLToolGrok(t *testing.T) {
	p, err := payload.Parse(grokDocPayload(t))
	if err != nil {
		t.Fatalf("payload.Parse: %v", err)
	}
	tests := []struct {
		name string
		p    payload.Payload
		env  map[string]string
		want string
	}{
		{"explicit grok on a populated payload", p, map[string]string{"GSL_TOOL": "grok"}, "grok"},
		{"case and whitespace tolerated", p, map[string]string{"GSL_TOOL": "  Grok "}, "grok"},
		{"no GSL_TOOL: a grok payload reads as claude (documented limit)", p, nil, "claude"},
		{"unknown GSL_TOOL value is ignored", p, map[string]string{"GSL_TOOL": "bogus"}, "claude"},
		{"grok with no payload (gsl status)", payload.Payload{}, map[string]string{"GSL_TOOL": "grok"}, "grok"},
		{"empty GSL_TOOL is ignored", payload.Payload{}, map[string]string{"GSL_TOOL": ""}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := deriveToolCtx(tc.p, envOf(tc.env)); got != tc.want {
				t.Errorf("deriveToolCtx = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNoUsagePage(t *testing.T) {
	agy := payload.Payload{Product: func() *string { s := "antigravity"; return &s }()}
	if !noUsagePage("grok", payload.Payload{}) {
		t.Error("grok has no known usage page; want noUsagePage")
	}
	if !noUsagePage("antigravity", agy) {
		t.Error("antigravity has no usage page; want noUsagePage")
	}
	if noUsagePage("claude", payload.Payload{}) {
		t.Error("claude has a usage page; want !noUsagePage")
	}
}

func TestBuildLinks_GrokHasNoClaudeUsageURL(t *testing.T) {
	l := buildLinks("underline", flags.Links{Enabled: true, Repo: true, DirGit: true, AI: true, Time: true}, "", true)
	if l.UsageURL != "" {
		t.Errorf("grok must not link to Claude's usage page: %q", l.UsageURL)
	}
	if render.DefaultClaudeUsageURL == "" {
		t.Fatal("test premise: Claude has a default usage URL")
	}
}

// renderWith runs `gsl render` end to end on payload with the given GSL_TOOL.
func renderWith(t *testing.T, stdin []byte, tool string) string {
	t.Helper()
	var out string
	withTempConfig(t, config.Default(), func() {
		t.Setenv("GSL_TOOL", tool)
		t.Setenv("HOME", t.TempDir()) // no ~/.claude/settings.json to read
		r, w, _ := os.Pipe()
		fmt.Fprint(w, string(stdin))
		_ = w.Close()
		orig := os.Stdin
		os.Stdin = r
		defer func() { os.Stdin = orig; _ = r.Close() }()
		out = captureStdout(t, func() {
			if err := runRender(renderCmd, nil); err != nil {
				t.Errorf("runRender: %v", err)
			}
		})
	})
	return out
}

func TestRender_GrokPayload(t *testing.T) {
	grok := renderWith(t, grokDocPayload(t), "grok")
	for _, want := range []string{"Grok Build", "12%", "demo"} {
		if !strings.Contains(grok, want) {
			t.Errorf("grok render missing %q; got: %q", want, grok)
		}
	}
	if strings.Contains(grok, "claude.ai/settings/usage") {
		t.Errorf("grok render must not link to Claude's usage page; got: %q", grok)
	}
	claude := renderWith(t, grokDocPayload(t), "")
	if !strings.Contains(claude, "claude.ai/settings/usage") {
		t.Errorf("without GSL_TOOL the same payload keeps the Claude usage link (regression guard); got: %q", claude)
	}
}

func TestRender_GrokDegradesOnEmptyAndBadStdin(t *testing.T) {
	for name, in := range map[string]string{"empty": "", "invalid": "{not json", "unrelated": `{"x":1}`} {
		t.Run(name, func(t *testing.T) {
			if out := renderWith(t, []byte(in), "grok"); strings.TrimSpace(out) == "" {
				t.Errorf("a grok status line must still render on %s stdin; got nothing", name)
			}
		})
	}
}
