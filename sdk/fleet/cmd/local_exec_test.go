package cmd

import (
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/runner"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/sshconf"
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
		name string
		cfg  map[string]string
		want bool
	}{
		{"our address", sshG("192.168.0.19", nil), true},
		{"our name, dialled as a name", sshG("desk", nil), true},
		{"our name, another case", sshG("DESK", nil), true},
		{"loopback", sshG("localhost", nil), true},
		{"another machine", sshG("192.168.0.50", nil), false},
		{"a longer name that only shares our short name", sshG("desk.corp.example", nil), false},
		{"our address, another login", sshG("192.168.0.19", map[string]string{"user": "root"}), false},
		{"our address, another sshd (container or VM port)", sshG("127.0.0.1", map[string]string{"port": "2222"}), false},
		{"our address through a jump host", sshG("192.168.0.19", map[string]string{"proxyjump": "bastion"}), false},
		{"our address through a proxy command", sshG("192.168.0.19", map[string]string{"proxycommand": "nc %h %p"}), false},
		{"proxyjump none is no hop", sshG("192.168.0.19", map[string]string{"proxyjump": "none"}), true},
		{"ssh could not resolve the alias", nil, false},
		{"ssh resolved no hostname", sshG("", nil), false},
	}
	for _, c := range cases {
		if got := runsHere(me, "op", c.cfg); got != c.want {
			t.Errorf("%s: runsHere = %v, want %v", c.name, got, c.want)
		}
	}
	if runsHere(me, "", sshG("192.168.0.19", nil)) {
		t.Error("an unknown current user must never match")
	}
}

// The dashboard's highlight calls an alias local when it merely NAMES this
// machine, even if its HostName is an address that is not ours (a stale
// lease, or a second box with the same name). ssh would have gone to that
// address, so running the script here instead would update the wrong
// machine and report the other one done.
func TestAnAliasNamingThisMachineIsNotEnoughToRunHere(t *testing.T) {
	me := localHost{Name: "desk", IPs: []string{"192.168.0.19"}}
	if !isLocalHost(sshconf.Host{Alias: "desk", HostName: "192.168.0.50"}, me) {
		t.Fatal("precondition: the highlight does match on the alias")
	}
	if runsHere(me, "op", sshG("192.168.0.50", nil)) {
		t.Fatal("ssh dials 192.168.0.50, which is not this machine: the host must stay on ssh")
	}
}

// One `ssh -G` per alias while a verdict is fresh — the TUI asks before
// every command — and a new one once it has aged out, with the machine's
// addresses read again: the dashboard outlives both config edits and
// network changes.
func TestLocalMatcherCachesBrieflyThenAsksAgain(t *testing.T) {
	now := time.Unix(1000, 0)
	me := localHost{Name: "desk", IPs: []string{"192.168.0.19"}}
	calls := 0
	m := newLocalMatcher(func() localHost { return me }, "op", func(string) map[string]string {
		calls++
		return sshG("192.168.0.19", nil)
	}, func() time.Time { return now })

	for i := 0; i < 3; i++ {
		if !m("mac1") {
			t.Fatal("mac1 is this machine")
		}
	}
	if calls != 1 {
		t.Fatalf("resolve ran %d times within the TTL, want 1", calls)
	}

	me = localHost{Name: "desk", IPs: []string{"10.0.0.7"}} // the laptop moved networks
	now = now.Add(localVerdictTTL + time.Second)
	if m("mac1") {
		t.Fatal("192.168.0.19 is no longer ours: an expired yes must not survive")
	}
	if calls != 2 {
		t.Fatalf("resolve ran %d times after expiry, want 2", calls)
	}
}

// The wake ladder asks a peer for $SSH_CONNECTION; only an ssh session has
// one, so its runner must never take the local lane.
func TestSSHOnlySwitchesTheLocalLaneOff(t *testing.T) {
	t.Setenv("FLEET_NO_LOCAL", "")
	e := runner.Exec{Local: func(string) bool { return true }}
	if !e.IsLocal("mac1") {
		t.Fatal("precondition")
	}
	got, ok := sshOnly(e).(runner.Exec)
	if !ok || got.IsLocal("mac1") {
		t.Fatal("sshOnly must return an Exec with no local host")
	}
	if _, ok := sshOnly(runner.Fake{}).(runner.Fake); !ok {
		t.Fatal("any other runner passes through unchanged")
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

// A Mac's ssh config entry pointed at its Bonjour name (`box-10524.local`)
// reaches it on Wi-Fi and Ethernet alike, but that name is not its hostname:
// macOS suffixes the Bonjour name when the plain one is taken on the LAN.
// Missing it sent this machine's own update over ssh, where the login
// keychain is locked and git's credential helper has no token.
func TestRunsHereWhenSSHDialsThisMacsBonjourName(t *testing.T) {
	me := localHost{Name: "BOX", IPs: []string{"192.168.0.19"}, MDNS: "BOX-10524.local"}
	cases := []struct {
		name string
		host string
		want bool
	}{
		{"our Bonjour name", "box-10524.local", true},
		{"our Bonjour name, rooted", "BOX-10524.local.", true},
		{"our hostname still matches", "box", true},
		{"another Mac's Bonjour name", "box.local", false},
		{"our Bonjour label under another domain", "box-10524.corp.example", false},
		{"our Bonjour label alone", "box-10524", false},
	}
	for _, c := range cases {
		if got := runsHere(me, "op", sshG(c.host, nil)); got != c.want {
			t.Errorf("%s (%s): runsHere = %v, want %v", c.name, c.host, got, c.want)
		}
	}
	if runsHere(localHost{Name: "box"}, "op", sshG(".local", nil)) {
		t.Error("a machine with no Bonjour name must not match a bare .local")
	}
}

// runsHere and the highlight agree on Bonjour names: with ours known, a
// `.local` target is ours only if it is ours, even when our hostname was set
// to the name another Mac now holds.
func TestRunsHereRefusesABonjourNameThatIsOnlyOurHostname(t *testing.T) {
	me := localHost{Name: "box.local", MDNS: "box-10524.local"}
	if runsHere(me, "op", sshG("box.local", nil)) {
		t.Error("box.local belongs to the other Mac once mDNS renamed us")
	}
	if !runsHere(me, "op", sshG("box-10524.local", nil)) {
		t.Error("our Bonjour name is still this machine")
	}
	if !runsHere(localHost{Name: "box.local"}, "op", sshG("box.local", nil)) {
		t.Error("with no Bonjour name known, the hostname rule is unchanged")
	}
}
