// Package glob matches slash paths against globs with `**` (any number of
// segments, including none), the form .shipit.yaml uses for paths and
// exemptions. Every other segment follows path.Match.
package glob

import (
	"path"
	"strings"
)

// Match reports whether name matches pattern.
func Match(pattern, name string) bool {
	return match(split(pattern), split(name))
}

// Any reports whether name matches any of the patterns.
func Any(patterns []string, name string) bool {
	for _, p := range patterns {
		if Match(p, name) {
			return true
		}
	}
	return false
}

func split(s string) []string {
	s = strings.Trim(strings.TrimPrefix(s, "./"), "/")
	if s == "" {
		return nil
	}
	return strings.Split(s, "/")
}

func match(p, n []string) bool {
	for len(p) > 0 {
		if p[0] == "**" {
			rest := p[1:]
			for i := 0; i <= len(n); i++ {
				if match(rest, n[i:]) {
					return true
				}
			}
			return false
		}
		if len(n) == 0 {
			return false
		}
		ok, err := path.Match(p[0], n[0])
		if err != nil || !ok {
			return false
		}
		p, n = p[1:], n[1:]
	}
	return len(n) == 0
}
