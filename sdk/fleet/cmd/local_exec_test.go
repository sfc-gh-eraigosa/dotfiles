package cmd

import (
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/runner"
)

// sshG is what `ssh -G` reports for the ordinary case: this user, port 22,
// no hop, at the given address.
func sshG(hostname string, over map[string]string) map[string]string {
	cfg := map[string]string{"hostname": hostname, "user": "op", "port": "22"}
	for k, v := range over {
		cfg[k] = v
	}
	return cfg
}

// A wrong yes here runs a script on the wrong machine or as the wrong user,
// so every way ssh could have ended up somewhere else has to say no.
func TestRunsHereOnlyWhenSSHWouldLandBackOnThisMachineAsThisUser(t *testing.T) {
	me := localHost{Name: "desk", IPs: []string{"192.168.0.19"}}
	cases := []struct {
		name  string
		alias string
		cfg   map[string]string
		want  bool
	}{
		{"our address", "mac1", sshG("192.168.0.19", nil), true},
		{"our name as the alias, no HostName", "desk", sshG("desk", nil), true},
		{"loopback", "self", sshG("localhost", nil), true},
		{"another machine", "pi1", sshG("192.168.0.50", nil), false},
		{"our address, another login", "mac1", sshG("192.168.0.19", map[string]string{"user": "root"}), false},
		{"our address, another sshd (container or VM port)", "vm", sshG("127.0.0.1", map[string]string{"port": "2222"}), false},
		{"our address through a jump host", "mac1", sshG("192.168.0.19", map[string]string{"proxyjump": "bastion"}), false},
		{"our address through a proxy command", "mac1", sshG("192.168.0.19", map[string]string{"proxycommand": "nc %h %p"}), false},
		{"proxyjump none is no hop", "mac1", sshG("192.168.0.19", map[string]string{"proxyjump": "none"}), true},
		{"ssh could not resolve the alias", "mac1", nil, false},
	}
	for _, c := range cases {
		if got := runsHere(c.alias, me, "op", c.cfg); got != c.want {
			t.Errorf("%s: runsHere = %v, want %v", c.name, got, c.want)
		}
	}
	if runsHere("mac1", me, "", sshG("192.168.0.19", nil)) {
		t.Error("an unknown current user must never match")
	}
}

// The TUI asks before every command it sends; `ssh -G` must run once per
// alias, not once per question.
func TestLocalMatcherResolvesEachAliasOnce(t *testing.T) {
	me := localHost{Name: "desk", IPs: []string{"192.168.0.19"}}
	calls := map[string]int{}
	m := newLocalMatcher(me, "op", func(alias string) map[string]string {
		calls[alias]++
		if alias == "mac1" {
			return sshG("192.168.0.19", nil)
		}
		return sshG("192.168.0.50", nil)
	})
	for i := 0; i < 3; i++ {
		if !m("mac1") || m("pi1") {
			t.Fatal("mac1 is this machine, pi1 is not")
		}
	}
	if calls["mac1"] != 1 || calls["pi1"] != 1 {
		t.Fatalf("resolve calls = %v, want one per alias", calls)
	}
}

func TestParseSSHSettingsKeepsTheFirstValueAndWholeValues(t *testing.T) {
	cfg := parseSSHSettings("hostname 192.168.0.19\nuser op\nport 22\nidentityfile ~/.ssh/a\nidentityfile ~/.ssh/b\nproxycommand nc %h %p\n\n")
	for k, want := range map[string]string{
		"hostname": "192.168.0.19", "user": "op", "port": "22",
		"identityfile": "~/.ssh/a", "proxycommand": "nc %h %p",
	} {
		if cfg[k] != want {
			t.Errorf("%s = %q, want %q", k, cfg[k], want)
		}
	}
}

// The capture header is where an operator reading a log later learns the
// step did not travel over ssh.
func TestTransportOfNamesOnlyTheLocalLane(t *testing.T) {
	t.Setenv("FLEET_NO_LOCAL", "")
	tr := transportOf(runner.Exec{Local: func(h string) bool { return h == "mac1" }})
	if tr("mac1") != "local" || tr("pi1") != "" {
		t.Fatalf("got %q / %q, want local / empty", tr("mac1"), tr("pi1"))
	}
	if transportOf(runner.Fake{})("mac1") != "" {
		t.Fatal("a runner with no local lane has nothing to name")
	}
}
