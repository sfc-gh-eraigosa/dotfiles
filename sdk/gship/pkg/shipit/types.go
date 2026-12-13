// Package shipit is the .shipit.yaml contract: the types, the solo and team
// presets, loading with presets and the rules overlay, and validation that
// reports unknown keys and refuses the keys that try to waive what no repo
// config may waive.
package shipit

import (
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// The five land gates, always on, in this order.
var FiveGates = []string{"reviews", "ci", "evidence", "shipped", "soak"}

// Config is a fully resolved .shipit.yaml: defaults, then the profile preset,
// then the file, then the file's `rules:` overlay.
type Config struct {
	Profile   string           `yaml:"profile" json:"profile"`
	Workers   map[string]any   `yaml:"workers" json:"workers,omitempty"`
	PlanSkill string           `yaml:"plan_skill" json:"plan_skill,omitempty"`
	Demo      Demo             `yaml:"demo" json:"demo"`
	Checks    []Check          `yaml:"checks" json:"checks,omitempty"`
	Validate  Validate         `yaml:"validate" json:"validate"`
	Review    Review           `yaml:"review" json:"review"`
	Merge     Merge            `yaml:"merge" json:"merge"`
	Ship      Ship             `yaml:"ship" json:"ship"`
	Verify    Verify           `yaml:"verify" json:"verify"`
	Revert    Revert           `yaml:"revert" json:"revert"`
	Retry     Retry            `yaml:"retry" json:"retry"`
	Record    Record           `yaml:"record" json:"record"`
	Soak      Soak             `yaml:"soak" json:"soak"`
	Gates     []Gate           `yaml:"gates" json:"gates"`
	Report    []string         `yaml:"report" json:"report,omitempty"`
	Hazards   []string         `yaml:"hazards" json:"hazards,omitempty"`
	Models    map[string]Model `yaml:"models" json:"models"`
	Budget    Budget           `yaml:"budget" json:"budget"`
	Status    Status           `yaml:"status" json:"status"`
}

// Demo is the show-and-tell rule.
type Demo struct {
	Skill    string   `yaml:"skill" json:"skill,omitempty"`
	Path     string   `yaml:"path" json:"path,omitempty"`
	Required bool     `yaml:"required" json:"required"`
	Exempt   []string `yaml:"exempt" json:"exempt,omitempty"`
}

// Check is a named command that must pass.
type Check struct {
	Name string `yaml:"name" json:"name"`
	Run  string `yaml:"run" json:"run"`
}

// Validate says how to run the real thing and where evidence goes.
type Validate struct {
	Run      string `yaml:"run" json:"run,omitempty"`
	Evidence string `yaml:"evidence" json:"evidence,omitempty"`
}

// Review holds the three kinds of review: native, second, human.
type Review struct {
	Native NativeReview `yaml:"native" json:"native"`
	Second SecondReview `yaml:"second" json:"second"`
	Human  HumanReview  `yaml:"human" json:"human"`
}

// NativeReview is the builder family's own review with a thinking model.
// Mode is always "required".
type NativeReview struct {
	Mode        string   `yaml:"mode" json:"mode"`
	Command     string   `yaml:"command" json:"command,omitempty"` // the slash command the agent would type
	Run         string   `yaml:"run" json:"run,omitempty"`         // headless shell template gship runs
	Family      string   `yaml:"family" json:"family,omitempty"`
	Effort      string   `yaml:"effort" json:"effort,omitempty"`
	Model       string   `yaml:"model" json:"model,omitempty"`
	After       string   `yaml:"after" json:"after,omitempty"`
	Skill       string   `yaml:"skill" json:"skill,omitempty"`
	MaxPromptKB int      `yaml:"max_prompt_kb" json:"max_prompt_kb,omitempty"`
	Timeout     Duration `yaml:"timeout" json:"timeout,omitempty"`
}

// SecondReview is a review by a different model family.
type SecondReview struct {
	Mode      string     `yaml:"mode" json:"mode"` // required | optional | off
	Reason    string     `yaml:"reason" json:"reason,omitempty"`
	Parallel  int        `yaml:"parallel" json:"parallel,omitempty"`
	Providers []Provider `yaml:"providers" json:"providers"`
}

// Provider is one second-review model family and how to run it headless.
type Provider struct {
	Name            string   `yaml:"name" json:"name"`
	Family          string   `yaml:"family" json:"family"`
	Command         string   `yaml:"command" json:"command,omitempty"`
	Skill           string   `yaml:"skill" json:"skill,omitempty"`
	Host            string   `yaml:"host" json:"host,omitempty"`
	MaxPromptKB     int      `yaml:"max_prompt_kb" json:"max_prompt_kb,omitempty"`
	Timeout         Duration `yaml:"timeout" json:"timeout,omitempty"`
	MaxCallsPerHour int      `yaml:"max_calls_per_hour" json:"max_calls_per_hour,omitempty"`
	Parallel        int      `yaml:"parallel" json:"parallel,omitempty"`
}

// HumanReview is the GitHub approval rule.
type HumanReview struct {
	Required    int      `yaml:"required" json:"required"`
	SelfApprove bool     `yaml:"self_approve" json:"self_approve"`
	Codeowners  bool     `yaml:"codeowners" json:"codeowners"`
	Approvers   []string `yaml:"approvers" json:"approvers,omitempty"` // logins or org/team
}

// Merge says how a PR is merged and who may trigger it.
type Merge struct {
	Command         string    `yaml:"command" json:"command,omitempty"`
	Approval        string    `yaml:"approval" json:"approval,omitempty"`
	Method          string    `yaml:"method" json:"method"` // squash | merge | rebase
	Via             string    `yaml:"via" json:"via"`       // queue | gh | command
	Label           string    `yaml:"label" json:"label,omitempty"`
	Who             string    `yaml:"who" json:"who"` // author | any-maintainer | human-only
	Require         []Require `yaml:"require" json:"require,omitempty"`
	ProtectBranches []string  `yaml:"protect_branches" json:"protect_branches,omitempty"`
}

// Ship is stage 7: what shipping means per path.
type Ship struct {
	Rules   []ShipRule `yaml:"rules" json:"rules,omitempty"`
	Shipped string     `yaml:"shipped" json:"shipped,omitempty"`
	When    string     `yaml:"when" json:"when"` // after-merge | on-tag | manual
}

// ShipRule matches changed paths; Check is the machine check for gate 4.
type ShipRule struct {
	Paths   []string   `yaml:"paths" json:"paths"`
	Command string     `yaml:"command" json:"command,omitempty"`
	Skill   string     `yaml:"skill" json:"skill,omitempty"`
	Shipped string     `yaml:"shipped" json:"shipped,omitempty"`
	Note    string     `yaml:"note" json:"note,omitempty"`
	Check   *ShipCheck `yaml:"check" json:"check,omitempty"`
}

// ShipCheck is a command that exits 0 when the artifact matches the merge
// commit; Contains, when set, must also appear in its output. Both accept
// the placeholders <merge>, <head>, <PR>, <repo>.
type ShipCheck struct {
	Run      string `yaml:"run" json:"run"`
	Contains string `yaml:"contains" json:"contains,omitempty"`
}

// Verify is stage 8 and what each soak tick re-reads.
type Verify struct {
	Health   []string `yaml:"health" json:"health,omitempty"`
	BaseURL  string   `yaml:"base_url" json:"base_url,omitempty"`
	Revision string   `yaml:"revision" json:"revision,omitempty"`
	Marker   string   `yaml:"marker" json:"marker,omitempty"`
	Browser  string   `yaml:"browser" json:"browser,omitempty"`
	Run      []Signal `yaml:"run" json:"run,omitempty"`
}

// Signal is one reading: a command, or prose that a person or agent reads.
// In YAML it is either a string or {name, run, stable}.
type Signal struct {
	Name   string `yaml:"name" json:"name"`
	Run    string `yaml:"run" json:"run,omitempty"`
	Prose  string `yaml:"-" json:"prose,omitempty"`
	Stable *bool  `yaml:"stable" json:"stable,omitempty"`
}

// IsStable: by default a reading must not change during the soak.
func (s Signal) IsStable() bool { return s.Stable == nil || *s.Stable }

// UnmarshalYAML accepts a string or a mapping.
func (s *Signal) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		s.Prose = n.Value
		s.Name = n.Value
		return nil
	}
	type plain Signal
	var p plain
	if err := n.Decode(&p); err != nil {
		return err
	}
	*s = Signal(p)
	if s.Name == "" {
		s.Name = s.Run
	}
	return nil
}

// Revert is how to read and restore the last known good state.
type Revert struct {
	LastKnownGood []Signal `yaml:"last_known_good" json:"last_known_good,omitempty"`
	Steps         []string `yaml:"steps" json:"steps,omitempty"`
}

// Retry bounds fix-and-retry attempts.
type Retry struct {
	Max int `yaml:"max" json:"max"`
}

// Record is where failure records go.
type Record struct {
	Path string `yaml:"path" json:"path,omitempty"`
}

// Soak is gate 5's schedule.
type Soak struct {
	Every Duration `yaml:"every" json:"every"`
	Total Duration `yaml:"total" json:"total"`
}

// Gate is one of the five (by name) or an extra {name, run}.
type Gate struct {
	Name string `yaml:"name" json:"name"`
	Run  string `yaml:"run" json:"run,omitempty"`
}

// UnmarshalYAML accepts a string or a mapping.
func (g *Gate) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		g.Name = n.Value
		return nil
	}
	type plain Gate
	var p plain
	if err := n.Decode(&p); err != nil {
		return err
	}
	*g = Gate(p)
	return nil
}

// Model is a job's model choice: {model, effort, max_agents} or "model/effort".
type Model struct {
	Model     string `yaml:"model" json:"model"`
	Effort    string `yaml:"effort" json:"effort,omitempty"`
	MaxAgents int    `yaml:"max_agents" json:"max_agents,omitempty"`
}

// UnmarshalYAML accepts "opus/high", "default", or a mapping.
func (m *Model) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		model, effort, _ := strings.Cut(n.Value, "/")
		m.Model, m.Effort = model, effort
		return nil
	}
	type plain Model
	var p plain
	if err := n.Decode(&p); err != nil {
		return err
	}
	*m = Model(p)
	return nil
}

// Budget caps one run's spend: warn at Warn, stop and ask at Stop.
type Budget struct {
	USD    float64 `yaml:"usd" json:"usd,omitempty"`
	Tokens int64   `yaml:"tokens" json:"tokens,omitempty"`
	Warn   Percent `yaml:"warn" json:"warn"`
	Stop   Percent `yaml:"stop" json:"stop"`
}

// Status is how often the main session posts a status line.
type Status struct {
	Every Duration `yaml:"every" json:"every"`
}

// Duration is a time.Duration written as "10m" or "2700s" in YAML.
type Duration time.Duration

// D returns the time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// UnmarshalYAML parses a Go duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(strings.TrimSpace(n.Value))
	if err != nil {
		return fmt.Errorf("line %d: %q is not a duration (want e.g. 10m, 2700s)", n.Line, n.Value)
	}
	*d = Duration(v)
	return nil
}

// MarshalJSON renders the duration as a string.
func (d Duration) MarshalJSON() ([]byte, error) {
	return []byte(`"` + time.Duration(d).String() + `"`), nil
}

// MarshalYAML renders the duration as a string.
func (d Duration) MarshalYAML() (any, error) { return time.Duration(d).String(), nil }

// UnmarshalJSON reads the string form MarshalJSON writes.
func (d *Duration) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("%q is not a duration", s)
	}
	*d = Duration(v)
	return nil
}
