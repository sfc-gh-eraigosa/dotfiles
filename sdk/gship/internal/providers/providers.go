// Package providers picks the second reviewer: the first configured provider
// whose family is not the author's and whose CLI is installed. It never
// returns the author's family, whatever else fails.
package providers

import (
	"strings"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/pkg/shipit"
)

// Candidate is one provider and why it is or is not usable.
type Candidate struct {
	Name   string `json:"name"`
	Family string `json:"family"`
	Via    string `json:"via"` // command | skill
	Probe  string `json:"probe,omitempty"`
	Usable bool   `json:"usable"`
	Reason string `json:"reason"`

	Provider shipit.Provider `json:"-"`
}

// Pick is the outcome: the chosen provider (empty when none) and the full
// fallback order with reasons.
type Pick struct {
	Author string      `json:"author_family"`
	Chosen string      `json:"chosen,omitempty"`
	Order  []Candidate `json:"order"`
}

// Usable returns the usable candidates in order.
func (p Pick) Usable() []Candidate {
	var out []Candidate
	for _, c := range p.Order {
		if c.Usable {
			out = append(out, c)
		}
	}
	return out
}

// Binary is the program a provider runs: the first word of its command, or
// its name when it has neither command nor skill.
func Binary(p shipit.Provider) string {
	if f := strings.Fields(p.Command); len(f) > 0 {
		return f[0]
	}
	return p.Name
}

// Choose ranks providers for an author family. lookPath answers
// `command -v`. A provider with a host is probed on that host by the run,
// not here; a skill provider is run by the agent and is not probed.
func Choose(list []shipit.Provider, author string, lookPath func(string) (string, error)) Pick {
	af := shipit.NormFamily(author)
	out := Pick{Author: af}
	for _, p := range list {
		p.Command, p.Skill, p.Host = strings.TrimSpace(p.Command), strings.TrimSpace(p.Skill), strings.TrimSpace(p.Host)
		c := Candidate{Name: p.Name, Family: shipit.NormFamily(p.Family), Provider: p, Via: "command"}
		if p.Skill != "" && p.Command == "" {
			c.Via = "skill"
		}
		switch {
		case af == "":
			c.Reason = "the author's family is unknown, so no provider can be told apart from it"
		case c.Family == "":
			c.Reason = "no family configured"
		case c.Family == af:
			c.Reason = "same family as the author (" + af + ")"
		case !shipit.SafeName(p.Name):
			c.Reason = "name " + p.Name + " is not a safe file name"
		case c.Via == "command" && p.Command == "":
			c.Reason = "no command or skill configured"
		case p.Host != "" && strings.HasPrefix(p.Host, "-"):
			c.Reason = "host " + p.Host + " starts with a dash"
		case c.Via == "skill":
			c.Usable, c.Reason = true, "skill "+p.Skill+" (run by the agent; not probed)"
		case p.Host != "":
			c.Usable, c.Reason = true, "runs on host "+p.Host+" (probed when it runs)"
		default:
			bin := Binary(p)
			c.Probe = "command -v " + bin
			if _, err := lookPath(bin); err != nil {
				c.Reason = bin + " not installed"
			} else {
				c.Usable, c.Reason = true, bin+" found"
			}
		}
		if c.Usable && out.Chosen == "" {
			out.Chosen = c.Name
		}
		out.Order = append(out.Order, c)
	}
	return out
}
