// Package cfginit writes a starter .shipit.yaml from what the repo's
// AGENTS.md (or CLAUDE.md) and Makefile already say. It asks nothing; each
// value carries a comment naming where it came from, and keys with nothing
// to go on are left out so the defaults apply.
package cfginit

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Result is what init wrote.
type Result struct {
	Path   string   `json:"path"`
	Source string   `json:"source"`
	Keys   []string `json:"keys"`
	Text   string   `json:"-"`
}

var target = regexp.MustCompile(`^([a-zA-Z0-9_.-]+):`)

// Build composes the starter for the repo at root.
func Build(root string) (*Result, error) {
	src := ""
	var doc string
	for _, n := range []string{"AGENTS.md", "CLAUDE.md"} {
		if b, err := os.ReadFile(filepath.Join(root, n)); err == nil { // #nosec G304 -- the repo's own docs
			src, doc = n, string(b)
			break
		}
	}
	res := &Result{Path: filepath.Join(root, ".shipit.yaml"), Source: src}
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	w("# .shipit.yaml — written by gship config init from %s. Review, then commit.", firstOf(src, "(no AGENTS.md found)"))
	w("# Keys left out use the defaults; see the shipit skill's shipit.example.yaml.")
	w("profile: solo                            # one person; use team for approvals and CODEOWNERS")
	res.Keys = append(res.Keys, "profile")

	if strings.Contains(doc, "gss feature") {
		w("")
		w("# %s names gss feature workers", src)
		w("workers:")
		w("  never_main: true")
		w("  save: gss feature checkpoint")
		res.Keys = append(res.Keys, "workers")
	}
	if strings.Contains(doc, "gss feature pr --ready --merge") {
		w("merge:                                   # %s: gss feature pr --ready --merge", src)
		w("  via: queue")
		w("  command: gss feature pr --ready --merge")
		res.Keys = append(res.Keys, "merge")
	}
	if strings.Contains(doc, "demos/") {
		w("")
		w("# %s mentions demos/", src)
		w("demo:")
		w("  path: \"demos/<date>-<slug>/README.md\"")
		w("  required: true")
		w("validate:")
		w("  evidence: \"demos/<date>-<slug>/evidence/\"")
		res.Keys = append(res.Keys, "demo", "validate")
	}
	targets := makeTargets(filepath.Join(root, "Makefile"))
	var checks []string
	for _, t := range []string{"test", "lint", "vet", "check"} {
		if slices.Contains(targets, t) {
			checks = append(checks, t)
		}
	}
	if len(checks) > 0 {
		w("")
		w("checks:                                  # Makefile targets")
		for _, t := range checks {
			w("  - {name: %s, run: make %s}", t, t)
		}
		res.Keys = append(res.Keys, "checks")
	}
	var health []string
	for _, h := range []string{"/livez", "/readyz", "/healthz"} {
		if strings.Contains(doc, h) {
			health = append(health, h)
		}
	}
	if len(health) > 0 {
		w("")
		w("verify:                                  # %s names these endpoints", src)
		w("  health: [%s]", strings.Join(quote(health), ", "))
		res.Keys = append(res.Keys, "verify")
	}
	if hz := hazards(doc); len(hz) > 0 {
		w("")
		w("hazards:                                 # %s: bullets under a Hazards/Gotchas heading", src)
		for _, h := range hz {
			w("  - %q", h)
		}
		res.Keys = append(res.Keys, "hazards")
	}
	res.Text = b.String()
	return res, nil
}

func quote(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = fmt.Sprintf("%q", s)
	}
	return out
}

func makeTargets(path string) []string {
	f, err := os.Open(path) // #nosec G304 -- the repo's own Makefile
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if m := target.FindStringSubmatch(sc.Text()); m != nil && !strings.HasPrefix(m[1], ".") {
			out = append(out, m[1])
		}
	}
	return out
}

// hazards collects bullets under headings that say Hazard or Gotcha.
func hazards(doc string) []string {
	var out []string
	in := false
	for _, l := range strings.Split(doc, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "#") {
			low := strings.ToLower(t)
			in = strings.Contains(low, "hazard") || strings.Contains(low, "gotcha")
			continue
		}
		if in && (strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ")) {
			out = append(out, strings.TrimSpace(t[2:]))
		}
	}
	return out
}

// Write writes the starter; it never overwrites unless force.
func Write(r *Result, force bool) error {
	if _, err := os.Stat(r.Path); err == nil && !force {
		return fmt.Errorf("%s exists; pass --force to overwrite or --stdout to print", r.Path)
	}
	return os.WriteFile(r.Path, []byte(r.Text), 0o600)
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
