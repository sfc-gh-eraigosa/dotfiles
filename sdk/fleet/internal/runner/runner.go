// Package runner is the single seam through which fleet touches a remote
// machine. Everything else in the tool is pure, so tests never open a socket.
package runner

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// waitDelay bounds Exec.RunStreamCtx's Wait() after a kill (see its
// comment). One second is generous for real ssh/install output to flush,
// while still keeping a controller-enforced timeout tight.
const waitDelay = 1 * time.Second

// Runner executes a command on a remote host.
type Runner interface {
	// Run executes non-interactively and returns stdout.
	Run(host string, argv ...string) (string, error)
	// RunInteractive hands the terminal to the remote command, so prompts
	// (notably install.sh's sudo prompt) reach the operator.
	RunInteractive(host string, argv ...string) error
	// RunStdin executes non-interactively with stdin piped to the remote
	// command. It exists so a sudo password can reach `sudo -S` WITHOUT ever
	// appearing in argv: /proc/<pid>/cmdline is world-readable on both ends,
	// so a secret passed as an argument leaks to every user on the box.
	RunStdin(host, stdin string, argv ...string) (string, error)
	// RunVia executes on host by relaying through peer (ssh -J). It exists for
	// the wake ladder: when the workstation cannot resolve a sleeping host at
	// layer 2, a peer that CAN reach it becomes the transport. The peer is a
	// hop only — authentication stays end-to-end workstation -> host, so the
	// peer never needs the workstation's keys.
	RunVia(peer, host string, argv ...string) (string, error)
	// RunStream is RunStdin that reports progress as it happens: every output
	// line is delivered on `lines` (closed when the command ends) and the final
	// error on `done`. It exists because output captured only at completion
	// tells the operator nothing while a ten-minute install is in flight.
	RunStream(host, stdin string, argv ...string) (lines <-chan string, done <-chan error)
	// RunStreamCtx is RunStream with a controller-enforced deadline: when ctx
	// is done before the remote command finishes, the LOCAL ssh child is
	// killed (not merely abandoned), so a per-attempt timeout in the
	// executor actually bounds wall-clock time instead of leaking a process
	// that outlives the caller's patience for it.
	RunStreamCtx(ctx context.Context, host, stdin string, argv ...string) (lines <-chan string, done <-chan error)
}

// Line is one line of remote output plus which stream produced it.
type Line struct {
	Text   string
	Stderr bool
}

// SplitStreamer is an OPTIONAL capability of a Runner: streaming with the two
// streams kept APART, so a consumer can tell a warning from progress. A host
// that prints "WARNING: apt-get update failed" and exits 0 is the case it
// exists for.
//
// It is deliberately NOT part of Runner: adding a method there would ripple
// into every other package's Runner test double (the same reasoning as
// updexec's interactiveCtxRunner). A consumer type-asserts for it and falls
// back to the merged stream, where every line is stdout.
type SplitStreamer interface {
	RunSplitStreamCtx(ctx context.Context, host, stdin string, argv ...string) (lines <-chan Line, done <-chan error)
}

// controlPersist is how long a master connection outlives the command that
// opened it. Long enough that a poll, then an update, then a config transfer
// all ride one authentication; short enough that a forgotten session does not
// linger for the rest of the day.
const controlPersist = "10m"

// controlPath uses %C — a fixed-length hash of (local host, remote host, port,
// user) — rather than the conventional %r@%h:%p. A literal path grows with the
// user and host name and can exceed the ~104-byte limit on a unix socket path,
// at which point multiplexing fails SILENTLY and every command starts
// prompting again: the exact symptom this exists to remove.
const controlPath = "~/.ssh/fleet-mux-%C"

// muxArgs enables SSH connection multiplexing.
//
// This is the answer to "stop asking me for credentials on every command". The
// first connection to a host authenticates normally — interactively, on a real
// terminal, with fleet never seeing the secret — and every later command rides
// that same socket and skips authentication ENTIRELY, including under
// BatchMode. It is strictly better than holding a password in memory: nothing
// is stored, it works for key and password auth alike, and it removes a full
// handshake per command.
//
// FLEET_NO_MUX is the escape hatch. Multiplexing interacts badly with some
// jump-host setups and with stale sockets, and an operator who hits that needs
// a way out that is not "edit the binary".
// MuxArgs exposes the multiplexing options to callers that shell out to ssh
// themselves — notably the TUI's interactive session, which must open the very
// socket the unattended commands will reuse.
func MuxArgs() []string { return muxArgs() }

func muxArgs() []string { return muxArgsWith("auto") }

// muxArgsWith spells the mux options with an explicit ControlMaster value, so a
// lane that must reuse but never create a master says so instead of patching
// the shared slice after the fact.
func muxArgsWith(master string) []string {
	if os.Getenv("FLEET_NO_MUX") != "" {
		return nil
	}
	return []string{
		"-o", "ControlMaster=" + master,
		"-o", "ControlPath=" + controlPath,
		"-o", "ControlPersist=" + controlPersist,
	}
}

// sshCmd is the ONE place an *exec.Cmd for ssh gets built. Every method below
// calls it instead of exec.Command/exec.CommandContext directly, so the
// locale filter (see filteredEnv) applies to every ssh invocation by
// construction rather than by each of seven call sites remembering to set it.
// It is a var, not a func, so a test can swap in a spy that records what
// would have run without any real ssh process ever starting.
var sshCmd = newSSHCmd

func newSSHCmd(ctx context.Context, argv []string) *exec.Cmd {
	c := exec.CommandContext(ctx, "ssh", argv...)
	c.Env = filteredEnv(os.Environ())
	return c
}

// filteredEnv drops LANG, LANGUAGE and every LC_* variable from env, keeping
// everything else (SSH_AUTH_SOCK, PATH, HOME, …) untouched.
//
// This machine's /etc/ssh/ssh_config sets `SendEnv LANG LC_*`, so ssh forwards
// the OPERATOR's locale to whatever host it connects to. A host that never
// installed that locale package answers with
// `/bin/bash: warning: setlocale: LC_ALL: cannot change locale (en_US.UTF-8)`
// on stderr, on every single command — which the TUI then badges as a
// warning on an otherwise healthy host. ssh can only forward what it finds in
// its own environment, so removing the variables here means SendEnv has
// nothing to send and each remote falls back to its own default locale.
func filteredEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if key == "LANG" || key == "LANGUAGE" || strings.HasPrefix(key, "LC_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// Exec is the real SSH-backed runner.
//
// User and Identities exist for probes addressed by RAW IP. No per-alias Host
// block in ~/.ssh/config can match an address, so ssh offers neither the fleet
// user nor the fleet key and the probe fails on credentials rather than on
// reachability. Both are empty for every alias-addressed call, which keeps
// ssh_config the single source of truth there. ssh expands a leading ~ in -i
// itself, so paths are passed through as written in the config.
//
// ScanKnownHosts is for the subnet sweep alone, which by definition meets
// addresses this machine has never connected to. Under BatchMode an unknown
// host key fails before authentication even starts, so on a fresh workstation
// (no known_hosts yet) every responder was reported "would not authenticate"
// without a single credential being tried. When set, it is the full
// UserKnownHostsFile list: a scratch file FIRST (ssh records an accepted key in
// the first file listed), then every file the operator's own config names, so a
// key that CHANGED in any of them is still refused and none of them is written.
// Empty for every other path.
type Exec struct {
	ConnectTimeout string
	User           string
	Identities     []string
	ScanKnownHosts []string
	// Local answers "is this alias the machine fleet is running on?". When it
	// says yes the command runs in a local shell instead of over ssh (see
	// cmd in local.go). Nil — the zero Exec — means no host is local. The
	// relay (RunVia) and bridge lanes never consult it: both exist to cross
	// a network.
	Local func(host string) bool
}

// scanTrustArgs is the probe-only policy described on Exec.
//
// accept-new completes authentication with hosts nobody has vouched for, so
// everything that would hand such a host more than a public-key signature is
// switched off here rather than trusted to the operator's config: a `Host *`
// with ForwardAgent yes would otherwise lend the agent to every device on the
// LAN that answers :22. Each path is quoted: the list is one whitespace-split
// value, and a TMPDIR with a space in it would split into two bogus files.
func (e Exec) scanTrustArgs() []string {
	if len(e.ScanKnownHosts) == 0 {
		return nil
	}
	quoted := make([]string, len(e.ScanKnownHosts))
	for i, f := range e.ScanKnownHosts {
		quoted[i] = `"` + f + `"`
	}
	return []string{
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile=" + strings.Join(quoted, " "),
		"-o", "ForwardAgent=no",
		"-o", "ForwardX11=no",
		"-o", "ClearAllForwardings=yes",
		"-o", "PermitLocalCommand=no",
		"-o", "SendEnv=-*",
	}
}

// connArgs is muxArgs for every lane but the scan probe. A probe that trusted a
// key via the scratch file must not leave a master behind: a later `fleet
// status` for that address would ride it for ControlPersist and skip host-key
// verification against the operator's real known_hosts entirely. It may still
// REUSE a master someone opened deliberately (ControlMaster=no), which is how a
// password-only host primed from the TUI stays identifiable.
func (e Exec) connArgs() []string {
	if len(e.ScanKnownHosts) == 0 {
		return muxArgs()
	}
	return muxArgsWith("no")
}

// identityArgs presents the credentials explicitly. It yields nothing when
// neither field is set, so the alias-addressed paths keep their exact argv.
func (e Exec) identityArgs() []string {
	var args []string
	if e.User != "" {
		args = append(args, "-l", e.User)
	}
	for _, id := range e.Identities {
		if id != "" {
			args = append(args, "-i", id)
		}
	}
	return args
}

func (e Exec) timeout() string {
	if e.ConnectTimeout == "" {
		return "6"
	}
	return e.ConnectTimeout
}

// baseArgs is the one place the unattended ssh options are spelled out, so no
// remote path can drift into a different set — a path missing the mux options
// would authenticate separately and prompt again.
func (e Exec) baseArgs(host string) []string {
	args := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=" + e.timeout()}
	args = append(args, e.identityArgs()...)
	args = append(args, e.scanTrustArgs()...)
	args = append(args, e.connArgs()...)
	return append(args, host)
}

// interactiveArgs is baseArgs for a session that OWNS the terminal: no
// BatchMode, because the whole point is to let ssh prompt. This is the
// connection that establishes the master socket every later command reuses.
func (e Exec) interactiveArgs(host string) []string { return InteractiveArgs(host) }

func (e Exec) Run(host string, argv ...string) (string, error) {
	out, err := e.cmd(context.Background(), host, e.baseArgs(host), argv).Output()
	return strings.TrimSpace(string(out)), err
}

func (e Exec) RunInteractive(host string, argv ...string) error {
	c := e.cmd(context.Background(), host, e.interactiveArgs(host), argv)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}

// RunInteractiveCtx is RunInteractive with a controller-enforced deadline:
// when ctx is done before the interactive remote command exits, the LOCAL
// ssh child is killed (not merely abandoned) — the same guarantee
// RunStreamCtx gives the batch lane, extended to the lane that owns a real
// terminal. Without it, a caller enforcing a deadline on an interactive step
// (updexec.Console.Interactive) could only detect the timeout, never
// actually stop the child holding the terminal (and, transitively, the
// clone a later restore step needs).
func (e Exec) RunInteractiveCtx(ctx context.Context, host string, argv ...string) error {
	c := e.cmd(ctx, host, e.interactiveArgs(host), argv)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	c.WaitDelay = waitDelay
	return c.Run()
}

// viaArgs builds the relay argv. Split out from RunVia so the ordering — which
// decides WHICH machine the command lands on — is asserted by a unit test
// instead of by opening a socket.
func viaArgs(peer, host, timeout string, argv []string) []string {
	base := []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=" + timeout,
	}
	// Deliberately NOT multiplexed. The relay lane exists because the direct
	// lane failed, so reusing a direct master here is backwards — and on a
	// client older than OpenSSH 8.4 the ControlPath token %C hashes only
	// %l%h%p%r (no %j), which makes the relayed and direct sockets the SAME
	// file: a live direct master would silently win and the peer would never
	// be used at all.
	//
	// The sharper reason survives even where %j is included: ConnectTimeout
	// does not apply to an already-established master, and the wake ladder's
	// budget is sized on the assumption that probing a dead host costs one
	// connect timeout. A hung master would blow it.
	//
	// ControlPath=none rather than merely omitting the options, so an
	// operator's own ssh_config cannot multiplex this lane behind our back.
	base = append(base, "-o", "ControlPath=none")
	base = append(base, "-J", peer, host)
	return append(base, argv...)
}

func (e Exec) RunVia(peer, host string, argv ...string) (string, error) {
	out, err := sshCmd(context.Background(), viaArgs(peer, host, e.timeout(), argv)).Output()
	return strings.TrimSpace(string(out)), err
}

func (e Exec) RunStdin(host, stdin string, argv ...string) (string, error) {
	base := e.baseArgs(host)
	c := e.cmd(context.Background(), host, base, argv)
	c.Stdin = strings.NewReader(stdin)
	// CombinedOutput: sudo writes its failure text to stderr, and that text is
	// the whole diagnosis when authentication fails.
	out, err := c.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// RunStream pipes the remote command's combined output back line by line.
// stdout and stderr share one pipe so the log reads in the order the remote
// produced it — install.sh writes progress to both. It is RunStreamCtx with
// a background (never-cancelled) context — no per-attempt deadline.
func (e Exec) RunStream(host, stdin string, argv ...string) (<-chan string, <-chan error) {
	return e.RunStreamCtx(context.Background(), host, stdin, argv...)
}

// RunStreamCtx is RunStream with ctx wired through exec.CommandContext: when
// ctx's deadline (or cancellation) fires before the remote command exits,
// the local ssh child is killed, not merely abandoned. This is what lets the
// executor enforce a per-attempt timeout that actually bounds wall-clock
// time.
func (e Exec) RunStreamCtx(ctx context.Context, host, stdin string, argv ...string) (<-chan string, <-chan error) {
	base := e.baseArgs(host)
	c := e.cmd(ctx, host, base, argv)
	c.Stdin = strings.NewReader(stdin)
	return streamCombined(c)
}

// streamCombined delivers c's output line by line with the stream tag dropped
// — the plumbing RunStreamCtx and RunBridgeCtx share, so the two lanes cannot
// drift in how they drain, kill, or wait. It is streamSplit merged, so there
// is still exactly one implementation of that plumbing.
func streamCombined(c *exec.Cmd) (<-chan string, <-chan error) {
	split, done := streamSplit(c)
	lines := make(chan string, 256)
	go func() {
		defer close(lines)
		for l := range split {
			lines <- l.Text
		}
	}()
	return lines, done
}

// streamSplit starts c with stdout and stderr on SEPARATE pipes, tagging each
// line with the stream that produced it.
//
// The cost of the split is that ordering BETWEEN the two streams is arrival
// order rather than the remote's exact interleaving (ordering WITHIN each
// stream is exact) — accepted in docs/mbo/designs/fleet-error-view.md §3.1,
// which is also why the TUI keeps stderr in the merged log pane and stamps
// every line with its arrival time.
//
// Both pipes MUST be drained CONCURRENTLY: one goroutine scanning stdout to
// completion and then stderr would let the unread pipe's buffer fill and wedge
// the remote command. Hence one scanner per pipe, a WaitGroup, and one closer.
func streamSplit(c *exec.Cmd) (<-chan Line, <-chan error) {
	lines := make(chan Line, 256)
	done := make(chan error, 1)

	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	c.Stdout, c.Stderr = outW, errW
	// WaitDelay bounds how long Wait() waits for output plumbing to drain
	// after a kill: without it, a killed ssh whose remote (or, in tests, a
	// stub) leaves a GRANDCHILD holding a pipe open can make Wait block for as
	// long as that orphan lives, silently defeating the whole point of a
	// controller-enforced deadline. After the delay, Wait force-closes the
	// pipes and returns instead.
	c.WaitDelay = waitDelay

	if err := c.Start(); err != nil {
		close(lines)
		done <- err
		return lines, done
	}

	go func() {
		// Closing both writers ends the scanners below; without it a reader
		// would block forever after the process exits.
		err := c.Wait()
		_ = outW.Close()
		_ = errW.Close()
		done <- err
	}()

	var wg sync.WaitGroup
	scan := func(r io.Reader, isErr bool) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024) // install logs have long lines
		for sc.Scan() {
			lines <- Line{Text: sc.Text(), Stderr: isErr}
		}
	}
	wg.Add(2)
	go scan(outR, false)
	go scan(errR, true)
	go func() {
		wg.Wait()
		close(lines)
	}()

	return lines, done
}

// RunSplitStreamCtx is RunStreamCtx with the two streams kept apart.
func (e Exec) RunSplitStreamCtx(ctx context.Context, host, stdin string, argv ...string) (<-chan Line, <-chan error) {
	c := e.cmd(ctx, host, e.baseArgs(host), argv)
	c.Stdin = strings.NewReader(stdin)
	return streamSplit(c)
}

// ErrFake is the canned failure used by Fake.
var ErrFake = errors.New("runner: fake ssh failure")

// Fake is a table-driven Runner for tests. Stdin records what was piped to
// each host so a test can assert a secret went over stdin and not argv; Via
// records which peer relayed to each host so a wake test can assert the peer
// ranking chose the peer it meant to.
type Fake struct {
	Out map[string]string
	// ErrOut is what the host writes to STDERR, replayed by
	// RunSplitStreamCtx after Out. A test scripts either or both.
	ErrOut map[string]string
	Err    map[string]error
	Stdin  map[string]string
	Via    map[string]string // host -> peer that relayed
	// Block, when true for a host, makes RunStreamCtx simulate a remote
	// command that never finishes on its own: it waits on ctx.Done() and
	// sends ctx.Err() on done, so a test can drive the controller-timeout
	// path deterministically without a real blocking process.
	Block map[string]bool
	// Argv, when non-nil, records every RunCtx argv per host so a provider
	// test can assert what ran where.
	Argv map[string][][]string
}

func (f Fake) Run(host string, _ ...string) (string, error) {
	if err, ok := f.Err[host]; ok {
		return "", err
	}
	return f.Out[host], nil
}

func (f Fake) RunInteractive(host string, _ ...string) error {
	if err, ok := f.Err[host]; ok {
		return err
	}
	return nil
}

// RunInteractiveCtx honours ctx like RunStreamCtx: when Block[host] is set
// it waits on ctx.Done() and returns ctx.Err(), simulating an interactive
// remote command a controller timeout has to kill; otherwise it behaves
// exactly like RunInteractive.
func (f Fake) RunInteractiveCtx(ctx context.Context, host string, argv ...string) error {
	if f.Block[host] {
		<-ctx.Done()
		return ctx.Err()
	}
	return f.RunInteractive(host, argv...)
}

func (f Fake) RunVia(peer, host string, _ ...string) (string, error) {
	if f.Via != nil {
		f.Via[host] = peer
	}
	// The relay is only a transport: the outcome belongs to the TARGET, so a
	// reachable peer must not make an unreachable host look like a success.
	if err, ok := f.Err[host]; ok {
		return "", err
	}
	return f.Out[host], nil
}

// RunStream replays Out[host] as lines, so a test can drive the streaming
// path deterministically with no process involved. It delegates to
// RunStreamCtx with a background context, matching Exec's RunStream/
// RunStreamCtx relationship.
func (f Fake) RunStream(host, stdin string, argv ...string) (<-chan string, <-chan error) {
	return f.RunStreamCtx(context.Background(), host, stdin, argv...)
}

// RunStreamCtx replays Out[host] as lines, unless Block[host] is set — in
// which case it waits on ctx.Done() and reports ctx.Err(), simulating a
// remote command a controller timeout has to kill.
func (f Fake) RunStreamCtx(ctx context.Context, host, stdin string, argv ...string) (<-chan string, <-chan error) {
	split, done := f.RunSplitStreamCtx(ctx, host, stdin, argv...)
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		for l := range split {
			lines <- l.Text
		}
	}()
	return lines, done
}

// RunSplitStreamCtx replays Out[host] as stdout and ErrOut[host] as stderr.
// It mirrors RunStreamCtx exactly — including recording stdin (tests assert
// the sudo secret travelled over stdin and NOT argv) and sending Err[host]
// from the same goroutine after the lines — because any divergence between
// the fake's two paths is a bug that only shows up in the tests using the
// other one.
func (f Fake) RunSplitStreamCtx(ctx context.Context, host, stdin string, _ ...string) (<-chan Line, <-chan error) {
	lines := make(chan Line, 64)
	done := make(chan error, 1)
	if f.Stdin != nil {
		f.Stdin[host] = stdin
	}
	if f.Block[host] {
		go func() {
			defer close(lines)
			<-ctx.Done()
			done <- ctx.Err()
		}()
		return lines, done
	}
	go func() {
		defer close(lines)
		for _, l := range strings.Split(f.Out[host], "\n") {
			if strings.TrimSpace(l) != "" {
				lines <- Line{Text: l}
			}
		}
		for _, l := range strings.Split(f.ErrOut[host], "\n") {
			if strings.TrimSpace(l) != "" {
				lines <- Line{Text: l, Stderr: true}
			}
		}
		done <- f.Err[host]
	}()
	return lines, done
}

func (f Fake) RunStdin(host, stdin string, _ ...string) (string, error) {
	if f.Stdin != nil {
		f.Stdin[host] = stdin
	}
	if err, ok := f.Err[host]; ok {
		return "", err
	}
	return f.Out[host], nil
}
