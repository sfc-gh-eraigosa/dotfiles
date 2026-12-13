package review

import (
	"encoding/json"
	"errors"
	"strings"
)

// Part is one prompt-sized slice of a diff.
type Part struct {
	Files []string `json:"files"`
	Text  string   `json:"-"`
}

// Split cuts a unified diff into parts of at most max bytes: whole files
// packed together where they fit, a large file cut at hunk boundaries (each
// piece keeps the file header), and a huge hunk cut by lines.
func Split(diff string, max int) []Part {
	if max < 512 {
		max = 512
	}
	type section struct{ file, text string }
	var secs []section
	for _, s := range splitBefore(diff, "diff --git ") {
		if strings.TrimSpace(s) == "" {
			continue
		}
		secs = append(secs, section{file: fileOf(s), text: s})
	}
	var parts []Part
	cur := Part{}
	flush := func() {
		if cur.Text != "" {
			parts = append(parts, cur)
		}
		cur = Part{}
	}
	add := func(file, text string) {
		if len(cur.Text)+len(text) > max {
			flush()
		}
		cur.Text += text
		if len(cur.Files) == 0 || cur.Files[len(cur.Files)-1] != file {
			cur.Files = append(cur.Files, file)
		}
	}
	for _, s := range secs {
		if len(s.text) <= max {
			add(s.file, s.text)
			continue
		}
		hunks := splitBefore(s.text, "@@ ")
		header := hunks[0]
		for _, h := range hunks[1:] {
			piece := header + h
			if len(piece) <= max {
				flush()
				add(s.file, piece)
				continue
			}
			for _, l := range byLines(h, max-len(header)) {
				flush()
				add(s.file, header+l)
			}
		}
		flush()
	}
	flush()
	return parts
}

// splitBefore splits s into pieces each starting at a line that begins with
// prefix; the first piece is what came before the first such line.
func splitBefore(s, prefix string) []string {
	lines := strings.SplitAfter(s, "\n")
	var out []string
	var b strings.Builder
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) && (b.Len() > 0 || len(out) > 0) {
			out = append(out, b.String())
			b.Reset()
		}
		b.WriteString(l)
	}
	out = append(out, b.String())
	if prefix == "diff --git " && len(out) > 0 && !strings.HasPrefix(out[0], prefix) && strings.TrimSpace(out[0]) == "" {
		out = out[1:]
	}
	return out
}

func byLines(s string, max int) []string {
	if max < 256 {
		max = 256
	}
	var out []string
	var b strings.Builder
	for _, l := range strings.SplitAfter(s, "\n") {
		if b.Len()+len(l) > max && b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
		if len(l) > max {
			l = l[:max-1] + "\n"
		}
		b.WriteString(l)
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

func fileOf(section string) string {
	first, _, _ := strings.Cut(section, "\n")
	if i := strings.LastIndex(first, " b/"); i >= 0 {
		return first[i+3:]
	}
	return strings.TrimPrefix(first, "diff --git ")
}

// Concern is one finding a reviewer reported.
type Concern struct {
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Severity string `json:"severity,omitempty"`
	Text     string `json:"text"`
}

// Verdict is the JSON a reviewer must end with.
type Verdict struct {
	Verdict  string    `json:"verdict"`
	Concerns []Concern `json:"concerns"`
}

// ErrNoVerdict means the output held no {verdict, concerns} object.
var ErrNoVerdict = errors.New("no JSON verdict found in the reviewer's output")

// ParseVerdict finds the last JSON object with a "verdict" key in out.
func ParseVerdict(out string) (Verdict, error) {
	for i := strings.LastIndex(out, "{"); i >= 0; i = strings.LastIndex(out[:i], "{") {
		var v Verdict
		dec := json.NewDecoder(strings.NewReader(out[i:]))
		if err := dec.Decode(&v); err == nil && v.Verdict != "" {
			v.Verdict = normVerdict(v.Verdict)
			if v.Concerns == nil {
				v.Concerns = []Concern{}
			}
			return v, nil
		}
		if i == 0 {
			break
		}
	}
	return Verdict{}, ErrNoVerdict
}

func normVerdict(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "approve", "approved", "lgtm", "pass", "ok":
		return "approve"
	case "changes", "request_changes", "changes_requested", "request-changes", "fail", "block":
		return "changes"
	}
	return "comment"
}
