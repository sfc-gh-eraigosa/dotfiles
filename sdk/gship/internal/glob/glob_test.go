package glob

import "testing"

func TestMatch(t *testing.T) {
	cases := []struct {
		pat, name string
		want      bool
	}{
		{"docs/**", "docs/a.md", true},
		{"docs/**", "docs/x/y/z.md", true},
		{"docs/**", "doc/a.md", false},
		{"**/*.md", "README.md", true},
		{"**/*.md", "a/b/c.md", true},
		{"**/*.md", "a/b/c.go", false},
		{"**", "anything/at/all", true},
		{"images/defs/web.yaml", "images/defs/web.yaml", true},
		{"images/defs/web.yaml", "images/defs/web.yml", false},
		{"web/**", "web", true},
		{"a/*/c", "a/b/c", true},
		{"a/*/c", "a/b/x/c", false},
		{"[", "x", false},
	}
	for _, c := range cases {
		if got := Match(c.pat, c.name); got != c.want {
			t.Errorf("Match(%q,%q)=%v want %v", c.pat, c.name, got, c.want)
		}
	}
	if !Any([]string{"x/**", "docs/**"}, "docs/a") || Any(nil, "a") {
		t.Fatal("Any")
	}
}
