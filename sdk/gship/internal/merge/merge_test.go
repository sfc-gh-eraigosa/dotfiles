package merge

import (
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

func TestDetectAndCommand(t *testing.T) {
	env := map[string]string{"CODEX_SANDBOX": "1"}
	if DetectAgent(func(k string) string { return env[k] }) != "CODEX_SANDBOX" {
		t.Fatal("agent")
	}
	for yaml, want := range map[string]string{
		"merge:\n  via: gh\n  method: merge\n":                 "gh pr merge 4 --repo a/b --merge",
		"merge:\n  via: queue\n":                               "gss feature pr --ready --merge",
		"merge:\n  via: queue\n  command: \"\"\n  label: go\n": "gh pr edit 4 --repo a/b --add-label go",
		"merge:\n  via: command\n  command: land <PR>\n":       "land 4",
	} {
		c, _, _ := shipit.Load([]byte(yaml))
		got, err := Command(c, 4, "a/b")
		if err != nil || got.String() != want {
			t.Errorf("%q: %q %v", yaml, got.String(), err)
		}
	}
	c := shipit.Defaults()
	c.Merge.Via = "teleport"
	if _, err := Command(c, 1, "a/b"); err == nil {
		t.Fatal("bad via")
	}
}
