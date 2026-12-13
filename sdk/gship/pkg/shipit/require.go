package shipit

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Require is one merge.require condition. In YAML: a name (checks,
// up_to_date, no_unresolved_threads, no_changes_requested, no_p0_alert,
// approvals; dashes accepted, label:X, no-label:X, approvals:N) or a one-key
// map (approvals: 1, labels: [x], no_labels: [x], no_p0_alert: "<command>").
type Require struct {
	Rule   string   `json:"rule"`
	N      int      `json:"n,omitempty"`      // approvals; -1 = review.human.required
	Labels []string `json:"labels,omitempty"` // labels / no_labels
	Run    string   `json:"run,omitempty"`    // no_p0_alert fallback command
}

// RequireRules are the canonical rule names.
var RequireRules = []string{"checks", "up_to_date", "no_unresolved_threads", "no_changes_requested", "no_p0_alert", "approvals", "labels", "no_labels"}

func canonRule(s string) string {
	s = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "-", "_")
	switch s {
	case "checks_green", "checks":
		return "checks"
	case "label":
		return "labels"
	case "no_label":
		return "no_labels"
	}
	return s
}

// ParseRequire reads one entry.
func ParseRequire(n *yaml.Node) (Require, error) {
	switch n.Kind {
	case yaml.ScalarNode:
		name, arg, has := strings.Cut(n.Value, ":")
		r := Require{Rule: canonRule(name), N: -1}
		switch {
		case r.Rule == "approvals" && has:
			v, err := strconv.Atoi(strings.TrimSpace(arg))
			if err != nil || v < 0 {
				return r, fmt.Errorf("approvals:%s is not a number", arg)
			}
			r.N = v
		case (r.Rule == "labels" || r.Rule == "no_labels") && has:
			r.Labels = []string{strings.TrimSpace(arg)}
		case has:
			return r, fmt.Errorf("%q takes no argument", n.Value)
		}
		return r, checkRule(r)
	case yaml.MappingNode:
		if len(n.Content) != 2 {
			return Require{}, fmt.Errorf("a merge.require map must have exactly one key")
		}
		k, v := n.Content[0], n.Content[1]
		r := Require{Rule: canonRule(k.Value), N: -1}
		switch r.Rule {
		case "approvals":
			x, err := strconv.Atoi(v.Value)
			if err != nil || x < 0 {
				return r, fmt.Errorf("approvals: %q is not a number >= 0", v.Value)
			}
			r.N = x
		case "labels", "no_labels":
			if v.Kind == yaml.SequenceNode {
				for _, c := range v.Content {
					r.Labels = append(r.Labels, c.Value)
				}
			} else {
				r.Labels = []string{v.Value}
			}
		case "no_p0_alert":
			r.Run = v.Value
		default:
			if v.Kind == yaml.ScalarNode && v.Value != "" && v.Value != "true" {
				return r, fmt.Errorf("%s takes no value", k.Value)
			}
		}
		return r, checkRule(r)
	}
	return Require{}, fmt.Errorf("merge.require entries are names or one-key maps")
}

func checkRule(r Require) error {
	for _, k := range RequireRules {
		if k == r.Rule {
			return nil
		}
	}
	return fmt.Errorf("%q is not a known rule (%s)", r.Rule, strings.Join(RequireRules, ", "))
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (r *Require) UnmarshalYAML(n *yaml.Node) error {
	v, err := ParseRequire(n)
	if err != nil {
		return err
	}
	*r = v
	return nil
}

// String renders the rule for reports.
func (r Require) String() string {
	switch {
	case r.Rule == "approvals" && r.N >= 0:
		return fmt.Sprintf("approvals: %d", r.N)
	case len(r.Labels) > 0:
		return r.Rule + ": " + strings.Join(r.Labels, ",")
	}
	return r.Rule
}

// Percent reads "80%", "0.8" or "80" as a fraction.
type Percent float64

// UnmarshalYAML implements yaml.Unmarshaler.
func (p *Percent) UnmarshalYAML(n *yaml.Node) error {
	s := strings.TrimSpace(n.Value)
	pct := strings.HasSuffix(s, "%")
	v, err := strconv.ParseFloat(strings.TrimSuffix(s, "%"), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return fmt.Errorf("line %d: %q is not a percent", n.Line, n.Value)
	}
	if pct || v > 1 {
		v /= 100
	}
	*p = Percent(v)
	return nil
}
