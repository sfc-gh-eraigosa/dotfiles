package cmd

import (
	"net"
	"os/exec"
	"os/user"
	"strings"
	"sync"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/runner"
)

// selfAwareRunner is the runner for the commands that act on the whole
// fleet, this machine included (update, tui, status): a host that turns out
// to be the machine fleet is running on is run in place, not over ssh to
// itself. See runner.Exec.cmd for why that matters.
func selfAwareRunner() runner.Exec {
	var who string
	if u, err := user.Current(); err == nil {
		who = u.Username
	}
	if underWSL() {
		// Under WSL the Windows host can share this kernel's addresses and
		// loopback (mirrored networking), so "our address, port 22" may be
		// the Windows sshd — a different OS. Nothing here can tell the two
		// apart, so nothing is local.
		return runner.Exec{}
	}
	return runner.Exec{Local: newLocalMatcher(detectLocal, who, sshSettings, time.Now)}
}

// sshOnly is r with the local lane switched off. The wake ladder needs it:
// its peer rung asks a peer for `$SSH_CONNECTION` to learn the workstation's
// address as that peer sees it, which only an ssh session can answer.
func sshOnly(r runner.Runner) runner.Runner {
	if e, ok := r.(runner.Exec); ok {
		e.Local = nil
		return e
	}
	return r
}

// localVerdictTTL is how long an answer is trusted. The dashboard stays open
// for hours while fleet itself rewrites ~/.ssh/config and a laptop changes
// network, so a verdict has to expire; half a minute keeps `ssh -G` off the
// path of every single command without letting a re-pointed alias run on the
// wrong machine for long.
const localVerdictTTL = 30 * time.Second

// newLocalMatcher answers "would ssh to this alias land back on this
// machine, as this user?". me, user, resolve and now are injected so the
// decision is a pure function of its inputs in a test; resolve is `ssh -G`
// and me is asked again with every fresh verdict, because the machine's
// addresses change under a long-lived dashboard.
func newLocalMatcher(me func() localHost, user string, resolve func(alias string) map[string]string, now func() time.Time) func(string) bool {
	type verdict struct {
		local bool
		at    time.Time
	}
	var mu sync.Mutex
	seen := map[string]verdict{}
	return func(alias string) bool {
		mu.Lock()
		v, ok := seen[alias]
		mu.Unlock()
		if ok && now().Sub(v.at) < localVerdictTTL {
			return v.local
		}
		// Resolved OUTSIDE the lock: status and the dashboard probe every
		// host at once, and a lock held across a subprocess would queue them
		// one behind another. Two goroutines resolving the same alias cost a
		// second `ssh -G`, nothing more.
		v = verdict{local: runsHere(me(), user, resolve(alias)), at: now()}
		mu.Lock()
		seen[alias] = v
		mu.Unlock()
		return v.local
	}
}

// runsHere is the decision. isLocalHost is not used: it was written for a
// highlight, where a wrong yes costs a colour, and it says yes on the alias
// alone. Here a wrong yes runs a script on the wrong machine or as the wrong
// user, so the only evidence accepted is what ssh itself would have done
// (`ssh -G`), and any doubt means "not local" — the host keeps going over
// ssh, exactly as before.
func runsHere(me localHost, user string, cfg map[string]string) bool {
	if len(cfg) == 0 {
		return false // ssh could not resolve the alias; let ssh report why
	}
	// A different login is a different home, clone and credentials.
	if user == "" || cfg["user"] != user {
		return false
	}
	// Our address on another port is somebody else's sshd: a container or a
	// VM published on this machine.
	if cfg["port"] != "22" {
		return false
	}
	// A hop decides where the connection really ends; the address alone no
	// longer does.
	for _, k := range []string{"proxyjump", "proxycommand"} {
		if v := cfg[k]; v != "" && v != "none" {
			return false
		}
	}
	return dialsThisMachine(cfg["hostname"], me)
}

// dialsThisMachine reports whether the address ssh would dial is this
// machine: loopback, one of its interface addresses, or — for a name — its
// own hostname. A literal address that is not ours is a no even when the
// alias is this machine's name: that is a stale lease or a second box with
// the same name, and ssh would have gone THERE.
func dialsThisMachine(target string, me localHost) bool {
	target = strings.TrimSpace(target)
	if target == "" {
		return false
	}
	if isLoopbackTarget(target) {
		return true
	}
	if ip := net.ParseIP(target); ip != nil {
		for _, a := range me.IPs {
			if other := net.ParseIP(a); other != nil && other.Equal(ip) {
				return true
			}
		}
		return false
	}
	// A Mac answers to its Bonjour name, which mDNS keeps unique on the LAN
	// and which is the one name that follows it across Wi-Fi and Ethernet.
	// When we know ours, a `.local` target is ours only if it IS ours: a
	// hostname set to `box.local` does not make `box.local` us once mDNS has
	// renamed us `box-10524` because another Mac holds it (isLocalHost's rule).
	if isBonjourTarget(target) && me.MDNS != "" {
		return sameWholeName(target, me.MDNS)
	}
	// Whole names only, case aside: `desk.corp.example` and `desk.local`
	// share a short name and are two machines.
	return sameWholeName(target, me.Name)
}

// sshSettings is every setting the local ssh client would apply to alias
// (`ssh -G`: Include, Host * and Match blocks resolved), keyed by ssh's
// lower-case name. The first value of a repeated key wins, as it does for
// ssh. Nil when ssh cannot say.
func sshSettings(alias string) map[string]string {
	out, err := exec.Command("ssh", "-G", "--", alias).Output()
	if err != nil {
		return nil
	}
	return parseSSHSettings(string(out))
}

// parseSSHSettings reads `ssh -G` output: one "key value…" per line.
func parseSSHSettings(out string) map[string]string {
	cfg := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		if _, dup := cfg[k]; !dup {
			cfg[k] = strings.TrimSpace(v)
		}
	}
	return cfg
}

// transportOf names how r reaches host, for the capture header: "local" for
// the machine fleet runs on, "" (ssh, the unremarkable case) otherwise.
func transportOf(r runner.Runner) func(host string) string {
	return func(host string) string {
		if l, ok := r.(interface{ IsLocal(string) bool }); ok && l.IsLocal(host) {
			return "local"
		}
		return ""
	}
}
