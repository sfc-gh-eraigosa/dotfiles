package shipit

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Names the config is looked up under, in order, in each directory.
var Names = []string{".shipit.yaml", filepath.Join(".claude", "shipit.yaml")}

// ErrNotFound means no config exists between the start dir and the git root.
var ErrNotFound = errors.New("no .shipit.yaml or .claude/shipit.yaml between here and the git root")

// GitRoot walks up from dir to the directory holding .git (a dir in a
// checkout, a file in a linked worktree).
func GitRoot(dir string) (string, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", fmt.Errorf("%s is not inside a git repository", dir)
		}
		d = parent
	}
}

// Find looks for the config from dir up to the git root.
func Find(dir string) (string, error) {
	root, err := GitRoot(dir)
	if err != nil {
		return "", err
	}
	d, _ := filepath.Abs(dir)
	for {
		for _, n := range Names {
			p := filepath.Join(d, n)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, nil
			}
		}
		if d == root {
			return "", ErrNotFound
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", ErrNotFound
		}
		d = parent
	}
}

// Finding is one thing config validation has to say.
type Finding struct {
	Kind    string `json:"kind"` // refused | invalid | unknown | warning
	Path    string `json:"path"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// Report is the outcome of loading a config.
type Report struct {
	Path     string    `json:"path,omitempty"`
	Profile  string    `json:"profile"`
	Findings []Finding `json:"findings"`
}

// Count returns how many findings are of this kind.
func (r Report) Count(kind string) int {
	n := 0
	for _, f := range r.Findings {
		if f.Kind == kind {
			n++
		}
	}
	return n
}

// Blocking reports a refused or invalid key (config check exits 2).
func (r Report) Blocking() bool { return r.Count("refused")+r.Count("invalid") > 0 }

// LoadFile reads and resolves a config file.
func LoadFile(path string) (*Config, Report, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the repo's own config
	if err != nil {
		return nil, Report{Path: path}, err
	}
	cfg, rep, err := Load(data)
	rep.Path = path
	return cfg, rep, err
}

// LoadDir finds the config from dir; no file means the defaults.
func LoadDir(dir string) (*Config, Report, error) {
	p, err := Find(dir)
	if errors.Is(err, ErrNotFound) {
		cfg, rep, err := Load(nil)
		rep.Findings = append(rep.Findings, Finding{Kind: "warning", Path: "", Message: "no .shipit.yaml found; using the defaults"})
		return cfg, rep, err
	}
	if err != nil {
		return nil, Report{}, err
	}
	return LoadFile(p)
}

// Load validates and resolves config bytes: defaults < profile preset <
// file < the file's rules: overlay. Refused and invalid keys are dropped
// (the rule they tried to change stays) and reported.
func Load(data []byte) (*Config, Report, error) {
	rep := Report{Findings: []Finding{}}
	var root yaml.Node
	file := map[string]any{}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := yaml.Unmarshal(data, &root); err != nil {
			return nil, rep, fmt.Errorf("parse: %w", err)
		}
		if err := yaml.Unmarshal(data, &file); err != nil {
			return nil, rep, fmt.Errorf("parse: %w", err)
		}
		if file == nil {
			file = map[string]any{}
		}
		file = stringKeys(file).(map[string]any)
		if len(root.Content) > 0 {
			rep.Findings = append(rep.Findings, validateTree(root.Content[0])...)
		}
	}
	for _, f := range rep.Findings {
		if f.Kind == "refused" || f.Kind == "invalid" || f.Kind == "unknown" {
			p := f.Path
			if p == "<<" {
				return nil, rep, errors.New("a top-level YAML merge key (<<) is not accepted in .shipit.yaml")
			}
			p = strings.TrimSuffix(p, ".<<") // a merge key was expanded into its parent: drop the parent
			deletePath(file, p)
		}
	}
	profile, _ := file["profile"].(string)
	if profile == "" {
		profile = "solo" // the skill's default profile
	}
	rep.Profile = profile

	merged := mustMap(defaultsYAML)
	deepMerge(merged, mustMap(presetsYAML[profile]))
	rules, _ := file["rules"].(map[string]any)
	delete(file, "rules")
	deepMerge(merged, file)
	if rules != nil {
		deepMerge(merged, rules)
	}
	merged["profile"] = profile
	normalizeModels(merged)

	out, err := yaml.Marshal(merged)
	if err != nil {
		return nil, rep, err
	}
	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		return nil, rep, fmt.Errorf("decode: %w", err)
	}
	rep.Findings = append(rep.Findings, checkResolved(&cfg)...)
	return &cfg, rep, nil
}

// checkResolved applies the rules that need the merged view.
func checkResolved(c *Config) []Finding {
	var fs []Finding
	def := mustConfig()
	// The soak cannot be shortened: a total under the default, or a re-check
	// interval longer than the total, is raised to the default.
	if c.Soak.Total < def.Soak.Total {
		fs = append(fs, Finding{Kind: "warning", Path: "soak.total", Message: fmt.Sprintf("soak.total %s is under the default %s; raised to the default", c.Soak.Total.D(), def.Soak.Total.D())})
		c.Soak.Total = def.Soak.Total
	}
	if c.Soak.Every <= 0 || c.Soak.Every > c.Soak.Total {
		fs = append(fs, Finding{Kind: "warning", Path: "soak.every", Message: fmt.Sprintf("soak.every %s is not between 0 and soak.total %s; raised to the default %s", c.Soak.Every.D(), c.Soak.Total.D(), def.Soak.Every.D())})
		c.Soak.Every = def.Soak.Every
	}
	fs = append(fs, checkReviewModels(c, def)...)
	if c.Review.Second.Mode != "required" && strings.TrimSpace(c.Review.Second.Reason) == "" {
		fs = append(fs, Finding{Kind: "invalid", Path: "review.second.reason", Message: fmt.Sprintf("review.second.mode %q needs a reason; treated as required", c.Review.Second.Mode)})
		c.Review.Second.Mode = "required"
	}
	if len(c.Review.Second.Providers) == 0 {
		c.Review.Second.Providers = def.Review.Second.Providers
	}
	for i, p := range c.Review.Second.Providers {
		if NormFamily(p.Family) == "" {
			fs = append(fs, Finding{Kind: "invalid", Path: fmt.Sprintf("review.second.providers[%d].family", i), Message: fmt.Sprintf("provider %q has no family; it can never be chosen", p.Name)})
			continue
		}
		if !SafeName(p.Name) {
			fs = append(fs, Finding{Kind: "invalid", Path: fmt.Sprintf("review.second.providers[%d].name", i), Message: fmt.Sprintf("provider name %q must be letters, digits, dot, dash or underscore (it names files)", p.Name)})
		}
		if strings.HasPrefix(strings.TrimSpace(p.Host), "-") {
			fs = append(fs, Finding{Kind: "invalid", Path: fmt.Sprintf("review.second.providers[%d].host", i), Message: fmt.Sprintf("provider host %q starts with a dash (an ssh option, not a host)", p.Host)})
		}
		if NormFamily(p.Family) == NormFamily(c.Review.Native.Family) {
			fs = append(fs, Finding{Kind: "warning", Path: fmt.Sprintf("review.second.providers[%d]", i), Message: fmt.Sprintf("provider %q is in the native family %q; it is skipped whenever that family wrote the code", p.Name, p.Family)})
		}
	}
	if c.Review.Native.Timeout <= 0 {
		c.Review.Native.Timeout = def.Review.Native.Timeout
	}
	if c.Review.Second.Parallel <= 0 {
		c.Review.Second.Parallel = 1
	}
	return fs
}

// modelRank orders the Claude tiers; 0 is a model gship cannot rank (another
// family's), which is accepted.
func modelRank(m string) int {
	m = strings.ToLower(m)
	switch {
	case strings.Contains(m, "opus"):
		return 3
	case strings.Contains(m, "sonnet"):
		return 2
	case strings.Contains(m, "haiku"):
		return 1
	}
	return 0
}

// EffortRank orders effort levels; 0 is not an effort level.
func EffortRank(e string) int {
	switch strings.ToLower(strings.TrimSpace(e)) {
	case "low":
		return 1
	case "medium":
		return 2
	case "high":
		return 3
	case "xhigh":
		return 4
	case "max":
		return 5
	}
	return 0
}

// checkReviewModels refuses a review or triage row (or review.native's own
// model and effort) below the default thinking model and effort, and puts
// the default back.
func checkReviewModels(c *Config, def *Config) []Finding {
	var fs []Finding
	below := func(model, effort string, d Model) string {
		if mr := modelRank(model); mr > 0 && mr < modelRank(d.Model) {
			return fmt.Sprintf("model %s is below the default %s", model, d.Model)
		}
		if effort != "" && EffortRank(effort) < EffortRank(d.Effort) {
			return fmt.Sprintf("effort %s is below the default %s", effort, d.Effort)
		}
		return ""
	}
	if c.Models == nil {
		c.Models = map[string]Model{}
	}
	for _, job := range []string{"native-review", "triage", "second-review"} {
		d := def.Models[job]
		m, ok := c.Models[job]
		if !ok || m.Model == "" {
			c.Models[job] = d
			continue
		}
		if job == "second-review" {
			continue // the provider's own model
		}
		if why := below(m.Model, m.Effort, d); why != "" {
			fs = append(fs, Finding{Kind: "refused", Path: "models." + job, Message: why + "; the default is used"})
			c.Models[job] = d
		}
	}
	nd := def.Models["native-review"]
	if why := below(c.Review.Native.Model, c.Review.Native.Effort, nd); why != "" {
		fs = append(fs, Finding{Kind: "refused", Path: "review.native", Message: why + "; the native review uses the default"})
		c.Review.Native.Model, c.Review.Native.Effort = "", ""
	}
	return fs
}

func mustConfig() *Config {
	var c Config
	if err := yaml.Unmarshal([]byte(defaultsYAML), &c); err != nil {
		panic(err)
	}
	return &c
}

// Defaults returns the built-in config (no file).
func Defaults() *Config { return mustConfig() }

func mustMap(s string) map[string]any {
	m := map[string]any{}
	if err := yaml.Unmarshal([]byte(s), &m); err != nil {
		panic(err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m
}

// stringKeys turns every nested map[any]any (a mapping with a non-string
// key) into map[string]any, so deletePath and deepMerge see every section.
func stringKeys(v any) any {
	switch m := v.(type) {
	case map[string]any:
		for k, x := range m {
			m[k] = stringKeys(x)
		}
		return m
	case map[any]any:
		out := make(map[string]any, len(m))
		for k, x := range m {
			out[fmt.Sprint(k)] = stringKeys(x)
		}
		return out
	case []any:
		for i, x := range m {
			m[i] = stringKeys(x)
		}
		return m
	}
	return v
}

// deepMerge merges src into dst: maps merge, everything else replaces. A
// null leaves the lower layer's value (null means "the default").
func deepMerge(dst, src map[string]any) {
	for k, v := range src {
		if v == nil {
			continue
		}
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				deepMerge(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
}

func normalizeModels(m map[string]any) {
	models, ok := m["models"].(map[string]any)
	if !ok {
		return
	}
	for old, neu := range modelAliases {
		if v, ok := models[old]; ok {
			models[neu] = v
			delete(models, old)
		}
	}
}

// deletePath removes a dotted path ("merge.approval", "rules.review.native")
// from the map. List paths ("gates[]", "ship.rules[0].x") drop the list.
func deletePath(m map[string]any, path string) {
	if path == "" {
		return
	}
	parts := strings.Split(path, ".")
	cur := m
	for i, p := range parts {
		if j := strings.Index(p, "["); j >= 0 {
			delete(cur, p[:j])
			return
		}
		if i == len(parts)-1 {
			delete(cur, p)
			return
		}
		next, ok := cur[p].(map[string]any)
		if !ok {
			return
		}
		cur = next
	}
}

// NormFamily maps model and CLI names onto a model family.
func NormFamily(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case s == "":
		return ""
	case slices.Contains([]string{"anthropic", "claude", "claude-api", "opus", "sonnet", "haiku"}, s) || strings.HasPrefix(s, "claude"):
		return "anthropic"
	case slices.Contains([]string{"google", "gemini", "agy", "antigravity"}, s) || strings.HasPrefix(s, "gemini"):
		return "google"
	case slices.Contains([]string{"xai", "grok"}, s) || strings.HasPrefix(s, "grok"):
		return "xai"
	case slices.Contains([]string{"openai", "gpt", "codex"}, s) || strings.HasPrefix(s, "gpt"):
		return "openai"
	case strings.HasPrefix(s, "qwen") || s == "alibaba":
		return "alibaba"
	case strings.HasPrefix(s, "llama") || s == "meta":
		return "meta"
	}
	return s
}

// SoakTicks is how many re-checks a soak takes.
func (c *Config) SoakTicks() int {
	if c.Soak.Every <= 0 {
		return 0
	}
	return int(time.Duration(c.Soak.Total) / time.Duration(c.Soak.Every))
}

// EvidenceTemplate is the evidence folder template: validate.evidence's
// first word, else the demo path's folder plus evidence/, else
// "shipit-evidence/".
func (c *Config) EvidenceTemplate() string {
	if f := strings.Fields(c.Validate.Evidence); len(f) > 0 {
		return strings.TrimSuffix(f[0], "/") + "/"
	}
	if c.Demo.Path != "" {
		return filepath.ToSlash(filepath.Dir(c.Demo.Path)) + "/evidence/"
	}
	return "shipit-evidence/"
}
