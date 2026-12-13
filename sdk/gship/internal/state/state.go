// Package state finds the evidence folder for a PR and reads and writes
// gship's JSON state files atomically, with a lock that parallel sub-agents
// can share.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Resolve turns an evidence template ("demos/<date>-<slug>/evidence/") into
// a folder by matching it against changed file paths. It returns the folder
// (relative, slash-separated, trailing slash) and the placeholder values it
// captured. A template with no placeholders is returned as is.
func Resolve(tmpl string, files []string) (string, map[string]string, error) {
	tmpl = strings.TrimSuffix(strings.TrimPrefix(tmpl, "./"), "/") + "/"
	re, names := templateRegex(tmpl)
	if len(names) == 0 {
		return tmpl, map[string]string{}, nil
	}
	found := map[string]map[string]string{}
	for _, f := range files {
		m := re.FindStringSubmatch(f)
		if m == nil {
			continue
		}
		vars := map[string]string{}
		for i, n := range names {
			vars[n] = m[i+1]
		}
		found[m[0]] = vars
	}
	if len(found) == 0 {
		return "", nil, fmt.Errorf("no changed file is under %s; pass --evidence <dir>", tmpl)
	}
	if len(found) > 1 {
		keys := make([]string, 0, len(found))
		for k := range found {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return "", nil, fmt.Errorf("more than one evidence folder matches %s (%s); pass --evidence <dir>", tmpl, strings.Join(keys, ", "))
	}
	for dir, vars := range found {
		return dir, vars, nil
	}
	return "", nil, errors.New("unreachable")
}

// placeholder is a <name> in a template.
var placeholder = regexp.MustCompile(`<([a-zA-Z_]+)>`)

// templateRegex builds an anchored prefix regex: each <name> captures one
// path segment fragment.
func templateRegex(tmpl string) (*regexp.Regexp, []string) {
	var names []string
	var b strings.Builder
	b.WriteString("^")
	last := 0
	for _, loc := range placeholder.FindAllStringSubmatchIndex(tmpl, -1) {
		b.WriteString(regexp.QuoteMeta(tmpl[last:loc[0]]))
		name := tmpl[loc[2]:loc[3]]
		names = append(names, name)
		if name == "date" {
			b.WriteString(`(\d{4}-\d{2}-\d{2})`)
		} else {
			b.WriteString(`([^/]+?)`)
		}
		last = loc[1]
	}
	b.WriteString(regexp.QuoteMeta(tmpl[last:]))
	return regexp.MustCompile(b.String()), names
}

// Fill substitutes captured values into another template (record.path).
func Fill(tmpl string, vars map[string]string) string {
	for k, v := range vars {
		tmpl = strings.ReplaceAll(tmpl, "<"+k+">", v)
	}
	return tmpl
}

// WriteJSON writes v to path atomically (temp file + rename), owner-only.
func WriteJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(path, append(b, '\n'))
}

// WriteFile writes data atomically.
func WriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ReadJSON reads path into v. A missing file returns os.ErrNotExist.
func ReadJSON(path string, v any) error {
	b, err := os.ReadFile(path) // #nosec G304 -- gship's own state files
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// AppendLine appends one line to path (O_APPEND; each write is one line, so
// concurrent appenders under the lock never interleave).
func AppendLine(path string, line []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- gship's own state files
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Lock is an exclusive lock held as a file created with O_EXCL. It is
// portable (no flock) and breaks a lock older than Stale, left by a
// process that died holding it.
type Lock struct{ path string }

// Stale is how old a lock file may get before it is broken.
var Stale = 30 * time.Second

// Acquire takes the lock at path, waiting up to wait.
func Acquire(path string, wait time.Duration) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- gship's own lock file
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
			return &Lock{path: path}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if st, serr := os.Stat(path); serr == nil && time.Since(st.ModTime()) > Stale {
			_ = os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("lock %s is held; try again", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Release drops the lock.
func (l *Lock) Release() {
	if l != nil {
		_ = os.Remove(l.path)
	}
}

// Matches returns the files that fall under the template's folder, for any
// placeholder values.
func Matches(tmpl string, files []string) []string {
	tmpl = strings.TrimSuffix(strings.TrimPrefix(tmpl, "./"), "/") + "/"
	re, _ := templateRegex(tmpl)
	var out []string
	for _, f := range files {
		if re.MatchString(f) {
			out = append(out, f)
		}
	}
	return out
}
