package shipit

import (
	"strings"
	"time"
)

func parseDur(s string) (time.Duration, error) { return time.ParseDuration(strings.TrimSpace(s)) }

// Fill replaces <key> placeholders in a template.
func Fill(tmpl string, vars map[string]string) string {
	for k, v := range vars {
		tmpl = strings.ReplaceAll(tmpl, "<"+k+">", v)
	}
	return tmpl
}
