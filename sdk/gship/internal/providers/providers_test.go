package providers

import (
	"errors"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

func look(have ...string) func(string) (string, error) {
	return func(b string) (string, error) {
		for _, h := range have {
			if h == b {
				return "/bin/" + b, nil
			}
		}
		return "", errors.New("not found")
	}
}

func TestChoose(t *testing.T) {
	def := shipit.Defaults().Review.Second.Providers
	cases := []struct {
		name, author string
		have         []string
		list         []shipit.Provider
		want         string
	}{
		{"first usable", "claude", []string{"grok", "agy", "ollama"}, def, "grok"},
		{"grok missing", "anthropic", []string{"agy", "ollama"}, def, "agy"},
		{"author is xai skips grok", "grok", []string{"grok", "agy"}, def, "agy"},
		{"only local", "anthropic", []string{"ollama"}, def, "local"},
		{"nothing installed", "anthropic", nil, def, ""},
		{"author google, only agy installed", "gemini", []string{"agy"}, def, ""},
		{"skill provider", "anthropic", nil, []shipit.Provider{{Name: "grok", Family: "xai", Skill: "conductor-second-review", Host: "spark"}}, "grok"},
		{"never author family even if it is the only one", "anthropic", []string{"claude"}, []shipit.Provider{{Name: "claude", Family: "anthropic", Command: "claude -p"}}, ""},
		{"no family", "anthropic", []string{"x"}, []shipit.Provider{{Name: "x", Command: "x"}}, ""},
		{"host provider", "anthropic", nil, []shipit.Provider{{Name: "grok", Family: "xai", Command: "grok -p", Host: "spark"}}, "grok"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := Choose(c.list, c.author, look(c.have...))
			if p.Chosen != c.want {
				t.Fatalf("chose %q want %q: %+v", p.Chosen, c.want, p.Order)
			}
			for _, cand := range p.Usable() {
				if cand.Family == p.Author {
					t.Fatalf("usable candidate in author family: %+v", cand)
				}
			}
			if len(p.Order) != len(c.list) {
				t.Fatal("order must list every provider")
			}
		})
	}
}

func TestChooseRefusesUnsafeProviders(t *testing.T) {
	for _, p := range []shipit.Provider{
		{Name: "grok", Family: "xai", Host: "spark"},                                // ssh with no command runs a login shell on the prompt
		{Name: "grok", Family: "xai", Command: "grok -p", Host: "-oProxyCommand=x"}, // an ssh option, not a host
		{Name: "../x", Family: "xai", Command: "grok -p"},                           // names a file outside review-raw
	} {
		if c := Choose([]shipit.Provider{p}, "anthropic", look("grok")); c.Chosen != "" {
			t.Errorf("%+v chosen: %+v", p, c.Order)
		}
	}
	if c := Choose(shipit.Defaults().Review.Second.Providers, "", look("grok")); c.Chosen != "" {
		t.Fatal("an unknown author family must choose nothing")
	}
}
