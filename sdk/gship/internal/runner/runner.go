// Package runner is the one seam through which gship runs other programs
// (gh, git, ssh, the repo's own commands). Production code uses Exec; tests
// inject a Fake so no test touches the network or a real CLI.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Cmd is one program invocation.
type Cmd struct {
	Name    string
	Args    []string
	Dir     string
	Stdin   string
	Env     []string // extra KEY=VALUE pairs, appended to the inherited env
	Timeout time.Duration
}

// Shell runs script through `sh -c`, the way the config's commands are run.
func Shell(script string) Cmd { return Cmd{Name: "sh", Args: []string{"-c", script}} }

// String renders the command as it would be typed; it is the evidence line
// and the key the Fake matches on.
func (c Cmd) String() string {
	if c.Name == "sh" && len(c.Args) == 2 && c.Args[0] == "-c" {
		return c.Args[1]
	}
	parts := []string{c.Name}
	for _, a := range c.Args {
		if a == "" || strings.ContainsAny(a, " \t\n'\"$`\\|&;<>(){}*?") {
			parts = append(parts, "'"+strings.ReplaceAll(a, "'", `'\''`)+"'")
		} else {
			parts = append(parts, a)
		}
	}
	return strings.Join(parts, " ")
}

// Result is what a command produced. Exit is -1 when it never ran.
type Result struct {
	Stdout   string        `json:"stdout,omitempty"`
	Stderr   string        `json:"stderr,omitempty"`
	Exit     int           `json:"exit"`
	Duration time.Duration `json:"-"`
	TimedOut bool          `json:"timed_out,omitempty"`
}

// OK reports a zero exit.
func (r Result) OK() bool { return r.Exit == 0 }

// Runner runs a Cmd. A non-zero exit is not an error; err is reserved for a
// command that could not be started.
type Runner interface {
	Run(ctx context.Context, c Cmd) (Result, error)
}

// Exec runs real processes.
type Exec struct{}

// DefaultTimeout bounds a command that names no timeout of its own, so no
// gate, merge or check can hang a run forever.
var DefaultTimeout = 30 * time.Minute

// Run implements Runner.
func (Exec) Run(ctx context.Context, c Cmd) (Result, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Name, c.Args...) // #nosec G204 -- gship runs the repo's own configured commands by design
	cmd.Dir = c.Dir
	// Run it in its own process group and kill the whole group on timeout,
	// so an `sh -c` script's children do not outlive it.
	killGroup(cmd)
	// A killed command whose children still hold stdout must not hang the
	// caller: give the pipes 2s after the kill, then close them.
	cmd.WaitDelay = 2 * time.Second
	if len(c.Env) > 0 {
		cmd.Env = append(cmd.Environ(), c.Env...)
	}
	if c.Stdin != "" {
		cmd.Stdin = strings.NewReader(c.Stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	start := time.Now()
	err := cmd.Run()
	res := Result{Stdout: out.String(), Stderr: errb.String(), Duration: time.Since(start)}
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.Exit = 124
		return res, nil
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
		res.Exit = 0
	case errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil:
		// It exited, but a child kept its output open past WaitDelay.
		res.Exit = cmd.ProcessState.ExitCode()
	case errors.As(err, &ee):
		res.Exit = ee.ExitCode()
	default:
		res.Exit = -1
		return res, fmt.Errorf("run %s: %w", c.Name, err)
	}
	return res, nil
}

// Fake answers commands from a table keyed by Cmd.String(). Unknown commands
// exit 127, like a shell that cannot find them. Calls are recorded.
type Fake struct {
	mu      sync.Mutex
	Answers map[string]Result
	// Func, when set, is consulted first; ok=false falls through to Answers.
	Func  func(c Cmd) (Result, bool)
	Calls []Cmd
}

// Run implements Runner.
func (f *Fake) Run(_ context.Context, c Cmd) (Result, error) {
	f.mu.Lock()
	f.Calls = append(f.Calls, c)
	fn := f.Func
	f.mu.Unlock()
	if fn != nil {
		if r, ok := fn(c); ok {
			return r, nil
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.Answers[c.String()]; ok {
		return r, nil
	}
	return Result{Exit: 127, Stderr: "fake: no answer for: " + c.String()}, nil
}

// Called reports whether a command with this rendering was run.
func (f *Fake) Called(s string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.Calls {
		if c.String() == s {
			return true
		}
	}
	return false
}

// Summary is the evidence form of one command: what ran, its exit, and the
// first lines of what it printed.
type Summary struct {
	Cmd     string `json:"cmd"`
	Exit    int    `json:"exit"`
	Summary string `json:"summary"`
}

// Summarize keeps at most n lines (and 400 bytes per line) of output.
func Summarize(c Cmd, r Result, n int) Summary {
	text := strings.TrimSpace(r.Stdout)
	if text == "" {
		text = strings.TrimSpace(r.Stderr)
	}
	return Summary{Cmd: c.String(), Exit: r.Exit, Summary: Head(text, n)}
}

// Head returns the first n lines of s, each cut to 400 bytes, with a marker
// when lines were dropped.
func Head(s string, n int) string {
	lines := strings.Split(s, "\n")
	extra := 0
	if len(lines) > n {
		extra = len(lines) - n
		lines = lines[:n]
	}
	for i, l := range lines {
		if len(l) > 400 {
			lines[i] = l[:400] + "…"
		}
	}
	out := strings.Join(lines, "\n")
	if extra > 0 {
		out += fmt.Sprintf("\n… (%d more lines)", extra)
	}
	return out
}
