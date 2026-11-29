package cmd

import (
	"os/exec"
	"os/user"
	"strings"
	"sync"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/sshconf"
)

// selfAwareRunner is the runner for the commands that act on the whole
// fleet, this machine included (update, tui, status): a host that turns out
// to be the machine fleet is running on is run in place, not over ssh to
// itself. See runner.Exec.Local for why that matters.
func selfAwareRunner() runner.Exec {
	var who string
	if u, err := user.Current(); err == nil {
		who = u.Username
	}
	return runner.Exec{Local: newLocalMatcher(detectLocal(), who, sshSettings)}
}

// newLocalMatcher answers "would ssh to this alias land back on this
// machine, as this user?" — once per alias, then from memory, because the
// TUI asks before every command it sends.
//
// me, user and resolve are injected so the decision is a pure function of
// its inputs in a test. resolve is `ssh -G`.
func newLocalMatcher(me localHost, user string, resolve func(alias string) map[string]string) func(string) bool {
	var mu sync.Mutex
	seen := map[string]bool{}
	return func(alias string) bool {
		mu.Lock()
		defer mu.Unlock()
		if v, ok := seen[alias]; ok {
			return v
		}
		v := runsHere(alias, me, user, resolve(alias))
		seen[alias] = v
		return v
	}
}

// runsHere is the decision. isLocalHost alone is not enough: it was written
// for a highlight, where a wrong yes costs a colour. Here a wrong yes runs a
// script on the wrong machine or as the wrong user, so everything ssh would
// have applied on the way is checked against what ssh itself resolves, and
// any doubt means "not local" — the host simply keeps going over ssh.
func runsHere(alias string, me localHost, user string, cfg map[string]string) bool {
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
	return isLocalHost(sshconf.Host{Alias: alias, HostName: cfg["hostname"]}, me)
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
