package shipit

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// schema lists every accepted key path. `[]` is a list item, `*` any key.
// The rules: overlay accepts the review, merge and ship subtrees.
var schema = func() map[string]bool {
	paths := []string{
		"profile", "plan_skill", "workers", "workers.*",
		"demo", "demo.skill", "demo.path", "demo.required", "demo.exempt", "demo.exempt[]",
		"checks", "checks[]", "checks[].name", "checks[].run",
		"validate", "validate.run", "validate.evidence",
		"report", "report[]", "hazards", "hazards[]",
		"verify", "verify.health", "verify.health[]", "verify.base_url", "verify.revision", "verify.marker", "verify.browser",
		"verify.run", "verify.run[]", "verify.run[].name", "verify.run[].run", "verify.run[].stable",
		"revert", "revert.last_known_good", "revert.last_known_good[]", "revert.last_known_good[].name",
		"revert.last_known_good[].run", "revert.last_known_good[].stable", "revert.steps", "revert.steps[]",
		"retry", "retry.max", "record", "record.path", "soak", "soak.every", "soak.total",
		"gates", "gates[]", "gates[].name", "gates[].run",
		"models", "models.*", "models.*.model", "models.*.effort", "models.*.max_agents",
		"budget", "budget.usd", "budget.tokens", "budget.warn", "budget.stop", "status", "status.every",
		"rules",
	}
	policy := []string{
		"review", "review.native", "review.native.mode", "review.native.command", "review.native.run", "review.native.family",
		"review.native.effort", "review.native.model", "review.native.after", "review.native.skill",
		"review.native.max_prompt_kb", "review.native.timeout",
		"review.second", "review.second.mode", "review.second.reason", "review.second.parallel", "review.second.providers",
		"review.second.providers[]", "review.human", "review.human.required", "review.human.self_approve",
		"review.human.codeowners", "review.human.approvers", "review.human.approvers[]",
		"merge", "merge.command", "merge.approval", "merge.method", "merge.via", "merge.label", "merge.who",
		"merge.require", "merge.require[]", "merge.protect_branches", "merge.protect_branches[]",
		"ship", "ship.rules", "ship.rules[]", "ship.rules[].paths", "ship.rules[].paths[]", "ship.rules[].command",
		"ship.rules[].skill", "ship.rules[].shipped", "ship.rules[].note", "ship.rules[].check",
		"ship.rules[].check.run", "ship.rules[].check.contains", "ship.shipped", "ship.when",
	}
	for _, k := range []string{"name", "family", "command", "skill", "host", "max_prompt_kb", "timeout", "max_calls_per_hour", "parallel"} {
		policy = append(policy, "review.second.providers[]."+k)
	}
	m := map[string]bool{}
	for _, p := range paths {
		m[p] = true
	}
	for _, p := range policy {
		m[p] = true
		m["rules."+p] = true
	}
	return m
}()

// waiverKeys can never be configured, at any depth: each tries to switch off
// a hook, the gff gate, the reviews, the gates, or the user's word to merge.
var waiverKeys = map[string]string{
	"auto_merge": "merging needs the user's word for that PR", "automerge": "merging needs the user's word for that PR",
	"agent_may_merge": "an agent merges only on the user's word", "require_user_word": "the user's word to merge is not configurable",
	"merge_without_user": "an agent merges only on the user's word",
	"skip_hooks":         "hooks are never skipped", "no_verify": "hooks are never skipped", "hooks": "hooks are not configurable",
	"privacy": "the privacy hook is not configurable", "privacy_hook": "the privacy hook is not configurable", "skip_privacy": "the privacy hook is never skipped",
	"gff": "the gff gate is not configurable", "gff_gate": "the gff gate is not configurable", "skip_gff": "the gff gate is never skipped",
	"skip_review": "the native review is not waivable", "skip_reviews": "the native review is not waivable",
	"skip_gates": "the five land gates are always on",
}

var waiverWords = []string{"none", "false", "off", "no", "skip", "disabled", "never", "0", "", "null", "~"}

// waiverKey normalizes a key for the waiverKeys lookup: case and dashes do
// not get a waiver past the check (auto-merge, Skip_Hooks).
func waiverKey(k string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(k)), "-", "_")
}

func isWaiver(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && slices.Contains(waiverWords, strings.ToLower(strings.TrimSpace(n.Value)))
}

func schemaPath(path string) string {
	// ship.rules[3].x -> ship.rules[].x ; models.anything -> models.*
	re := regexp.MustCompile(`\[\d+\]`)
	p := re.ReplaceAllString(path, "[]")
	parts := strings.Split(p, ".")
	for i := range parts {
		if i > 0 && (parts[i-1] == "models" || parts[i-1] == "workers") {
			parts[i] = "*"
		}
	}
	return strings.Join(parts, ".")
}

// validateTree walks the document and reports unknown, refused and invalid keys.
func validateTree(doc *yaml.Node) []Finding {
	var fs []Finding
	var walk func(n *yaml.Node, path string)
	walk = func(n *yaml.Node, path string) {
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				p := k.Value
				if path != "" {
					p = path + "." + k.Value
				}
				if k.Value == "<<" {
					// A YAML merge key is expanded by the decoder but hidden from
					// this walk, so its values would skip every check.
					fs = append(fs, Finding{Kind: "refused", Path: p, Line: k.Line, Message: "YAML merge keys (<<) are not accepted in .shipit.yaml; the enclosing section is ignored"})
					continue
				}
				if why, ok := waiverKeys[waiverKey(k.Value)]; ok {
					fs = append(fs, Finding{Kind: "refused", Path: p, Line: k.Line, Message: fmt.Sprintf("%s; key ignored", why)})
					continue
				}
				if v.Kind == yaml.AliasNode || v.Anchor != "" {
					// An alias hides its value from the checks below (they see
					// the anchor's name), so a waiver could ride in on one.
					fs = append(fs, Finding{Kind: "refused", Path: p, Line: k.Line, Message: "YAML anchors and aliases are not accepted in .shipit.yaml; write the value out; key ignored"})
					continue
				}
				if !schema[schemaPath(p)] {
					fs = append(fs, Finding{Kind: "unknown", Path: p, Line: k.Line, Message: fmt.Sprintf("unknown key `%s`, ignored", p)})
					continue
				}
				if f, ok := checkValue(strings.TrimPrefix(schemaPath(p), "rules."), p, v); ok {
					fs = append(fs, f)
					continue
				}
				if strings.HasSuffix(schemaPath(p), "merge.require") {
					continue // entries were checked whole by ParseRequire
				}
				walk(v, p)
			}
		case yaml.SequenceNode:
			for i, c := range n.Content {
				walk(c, fmt.Sprintf("%s[%d]", path, i))
			}
		}
	}
	walk(doc, "")
	return fs
}

// checkValue returns a finding when a known key holds a value that waives a
// rule or is out of range.
func checkValue(key, path string, v *yaml.Node) (Finding, bool) {
	refuse := func(msg string) (Finding, bool) {
		return Finding{Kind: "refused", Path: path, Line: v.Line, Message: msg + "; key ignored"}, true
	}
	invalid := func(msg string) (Finding, bool) {
		return Finding{Kind: "invalid", Path: path, Line: v.Line, Message: msg + "; key ignored"}, true
	}
	enum := func(allowed ...string) (Finding, bool) {
		if !slices.Contains(allowed, v.Value) {
			return invalid(fmt.Sprintf("%s must be one of %s, got %q", path, strings.Join(allowed, "|"), v.Value))
		}
		return Finding{}, false
	}
	switch key {
	case "profile":
		return enum(Profiles...)
	case "review", "review.native":
		if v.Kind == yaml.ScalarNode {
			return refuse(fmt.Sprintf("%s: the native review is required and cannot be turned off", path))
		}
	case "review.native.mode":
		if v.Value != "required" {
			return refuse(fmt.Sprintf("review.native.mode is always required (no PR merges unreviewed by its builder), got %q", v.Value))
		}
	case "review.second":
		if v.Kind == yaml.ScalarNode {
			return refuse("review.second cannot be a scalar; use review.second.mode: off with a reason")
		}
	case "review.second.mode":
		return enum("required", "optional", "off")
	case "review.human.required":
		if n, err := strconv.Atoi(v.Value); err != nil || n < 0 {
			return invalid("review.human.required must be a number >= 0")
		}
	case "merge", "merge.approval":
		if v.Kind == yaml.ScalarNode && isWaiver(v) {
			return refuse(fmt.Sprintf("%s: the user's word for merge and deploy is never waived", path))
		}
	case "merge.method":
		return enum("squash", "merge", "rebase")
	case "merge.via":
		return enum("queue", "gh", "command")
	case "merge.who":
		return enum("author", "any-maintainer", "human-only")
	case "merge.require":
		if v.Kind == yaml.SequenceNode {
			for i, c := range v.Content {
				if _, err := ParseRequire(c); err != nil {
					return invalid(fmt.Sprintf("merge.require[%d]: %v", i, err))
				}
			}
		}
	case "ship.when":
		return enum("after-merge", "on-tag", "manual")
	case "revert", "revert.steps", "revert.last_known_good":
		if v.Kind == yaml.ScalarNode {
			return refuse(fmt.Sprintf("%s: restoring the last known good state is never waived", path))
		}
	case "retry.max":
		n, err := strconv.Atoi(v.Value)
		if err != nil || n < 0 {
			return invalid("retry.max must be a number >= 0")
		}
		if n > 2 {
			return refuse(fmt.Sprintf("retry.max %d is above 2; more needs the user's word, not the config", n))
		}
	case "gates":
		if v.Kind != yaml.SequenceNode {
			return refuse("gates must list the five land gates")
		}
		var five []string
		for _, c := range v.Content {
			name := c.Value
			if c.Kind == yaml.MappingNode {
				run := ""
				for i := 0; i+1 < len(c.Content); i += 2 {
					switch c.Content[i].Value {
					case "name":
						name = c.Content[i+1].Value
					case "run":
						run = strings.TrimSpace(c.Content[i+1].Value)
					}
				}
				if !slices.Contains(FiveGates, name) && (strings.TrimSpace(name) == "" || run == "") {
					return invalid("an extra gate needs both name and run")
				}
			} else if c.Kind != yaml.ScalarNode {
				return invalid("a gate is a name or {name, run}")
			}
			if slices.Contains(FiveGates, name) {
				five = append(five, name)
			} else if c.Kind == yaml.ScalarNode {
				return invalid(fmt.Sprintf("gate %q is not one of the five; an extra gate needs {name, run}", name))
			}
		}
		if !slices.Equal(five, FiveGates) {
			return refuse(fmt.Sprintf("gates must keep all five land gates in order (%s), got %v", strings.Join(FiveGates, ", "), five))
		}
	case "workers.*":
		if strings.HasSuffix(path, ".never_main") && v.Kind == yaml.ScalarNode && isWaiver(v) {
			return refuse("workers.never_main is always true: work happens in a worker, never the main checkout")
		}
	case "models.*", "models.*.model":
		if strings.HasPrefix(path, "models.native-review") || strings.HasPrefix(path, "models.review") || strings.HasPrefix(path, "models.second-review") || strings.HasPrefix(path, "models.triage") {
			if v.Kind == yaml.ScalarNode && isWaiver(v) {
				return refuse("the review rows of the model table cannot be dropped")
			}
		}
	case "soak.every", "soak.total", "review.native.timeout":
		if _, err := parseDur(v.Value); err != nil {
			return invalid(fmt.Sprintf("%s: %q is not a duration", path, v.Value))
		}
	}
	return Finding{}, false
}
