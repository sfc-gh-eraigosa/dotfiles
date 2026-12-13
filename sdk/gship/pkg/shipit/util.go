package shipit

import (
	"regexp"
	"strings"
	"time"
)

func parseDur(s string) (time.Duration, error) { return time.ParseDuration(strings.TrimSpace(s)) }

var placeholder = regexp.MustCompile(`<([A-Za-z_]+)>`)

// Fill replaces <key> placeholders in a template in one pass: a value that
// itself holds a <placeholder> is not expanded again. Unknown placeholders
// stay as they are.
func Fill(tmpl string, vars map[string]string) string {
	return placeholder.ReplaceAllStringFunc(tmpl, func(m string) string {
		if v, ok := vars[m[1:len(m)-1]]; ok {
			return v
		}
		return m
	})
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// SafeName reports whether s can name a file or folder gship writes: no
// separators, no "..", no leading dot or dash.
func SafeName(s string) bool { return safeName.MatchString(s) && !strings.Contains(s, "..") }

// shellSafe is a value that means the same thing to sh quoted or not.
var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]*$`)

// ShellQuote returns v unchanged when it holds no shell syntax, else v in
// single quotes.
func ShellQuote(v string) string {
	if v != "" && shellSafe.MatchString(v) {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// FillShell is Fill for a template that sh -c runs: a value with shell
// syntax in it is single-quoted, so a placeholder can never inject a
// command (a repo name, a model, a URL).
func FillShell(tmpl string, vars map[string]string) string {
	q := make(map[string]string, len(vars))
	for k, v := range vars {
		q[k] = ShellQuote(v)
	}
	return Fill(tmpl, q)
}

// repoRe is GitHub's owner/name shape.
var repoRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$`)

// ValidRepo reports whether s is an owner/name GitHub accepts.
func ValidRepo(s string) bool {
	return repoRe.MatchString(s) && !strings.HasSuffix(s, "/.") && !strings.HasSuffix(s, "/..")
}
