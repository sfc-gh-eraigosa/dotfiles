package cmd

import (
	"context"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/sshconf"
)

// localGlyph prefixes the header badge. Colour alone must not be the only
// cue that says "you are here"; the glyph carries it on a mono terminal and
// for anyone who cannot separate the palette.
const localGlyph = "⌂"

// localColor is the "this is the machine you are typing on" colour. It is
// deliberately NOT one of the drift classes' colours (green/yellow/magenta/
// red/orange) — location is a different question from status, and reusing a
// status colour for it would make "up to date" and "this is me" look alike.
const localColor = "213"

// localColorFor is localColor for a palette: the light pink 213 is for dark
// backgrounds, so light gets a deep pink (162) and dark8 the terminal's own
// bright magenta (13), which basic-ANSI terminals recolor with their theme.
func localColorFor(palette string) string {
	switch palette {
	case "light":
		return "162"
	case "dark8":
		return "13"
	}
	return localColor
}

// localHost is who THIS machine is, in the only two terms an ssh config can
// be matched against: the name it calls itself, and the addresses it answers
// on. Both are captured once at startup and then treated as data, so every
// matching decision below is a pure function.
type localHost struct {
	Name string   // os.Hostname(), FQDN or short as the machine reports it
	IPs  []string // every non-loopback interface address, v4 and v6
	// MDNS is the macOS Bonjour name, "<LocalHostName>.local"; empty
	// elsewhere. It is a name of its own, not a spelling of Name: macOS
	// suffixes it ("box-10524") when another machine on the LAN already
	// answers to "box", so an ssh config pointed at it (it follows the Mac
	// across Wi-Fi and Ethernet, unlike an address) never matches Name.
	MDNS string
}

// detectLocal is the single impure edge: it asks the OS who we are. Callers
// hold the result and pass it to isLocalHost, which stays testable.
func detectLocal() localHost {
	var me localHost
	if n, err := os.Hostname(); err == nil {
		me.Name = strings.TrimSpace(n)
	}
	me.IPs = localInterfaceIPs()
	if runtime.GOOS == "darwin" {
		me.MDNS = bonjour.get()
	}
	return me
}

// bonjour is this Mac's Bonjour name, shared by every verdict: detectLocal
// runs once per host per localVerdictTTL, every host at once under status,
// and one subprocess per host per round would be a cost for a name that
// rarely changes.
var bonjour = &bonjourCache{
	read: func() string { return mdnsName(bonjourLocalHostName()) },
	now:  time.Now,
}

// bonjourCache keeps the Bonjour name for a while, not for the process:
// macOS renames it on a conflict (`box-10524` → `box-10525`) while a
// dashboard stays open, so a found name is read again after localVerdictTTL,
// and a miss (scutil slow or failing) is retried after bonjourMissTTL rather
// than kept — an empty name is exactly the bug that sent this Mac's own
// update over ssh. The lock is held across the read, so a burst of verdicts
// costs one scutil, not one per host.
type bonjourCache struct {
	read func() string
	now  func() time.Time

	mu  sync.Mutex
	val string
	at  time.Time
	ok  bool
}

// bonjourMissTTL is how long an empty answer is trusted before scutil is
// asked again: long enough that a burst of verdicts does not queue behind a
// slow configd, short enough that the next round tries again.
const bonjourMissTTL = 5 * time.Second

func (c *bonjourCache) get() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ttl := localVerdictTTL
	if c.val == "" {
		ttl = bonjourMissTTL
	}
	if c.ok && c.now().Sub(c.at) < ttl {
		return c.val
	}
	c.val, c.at, c.ok = c.read(), c.now(), true
	return c.val
}

// bonjourLocalHostName is the Mac's Bonjour name without its domain
// (`scutil --get LocalHostName`), or "" when scutil cannot say. It reads the
// system configuration store, not the network, and answers in milliseconds;
// the bound keeps a wedged configd from stalling the dashboard's start.
func bonjourLocalHostName() string {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "scutil", "--get", "LocalHostName").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// mdnsName is the name Bonjour answers to for a LocalHostName: the name
// plus ".local". Empty in, empty out, so a Mac that reports nothing matches
// nothing.
func mdnsName(localHostName string) string {
	if localHostName == "" {
		return ""
	}
	return localHostName + ".local"
}

// sameWholeName compares two names whole, case and a trailing root dot
// aside. Unlike sameMachineName it never shortens: `desk.local` and
// `desk.corp.example` are two machines.
func sameWholeName(a, b string) bool {
	a = strings.TrimSuffix(strings.TrimSpace(a), ".")
	b = strings.TrimSuffix(strings.TrimSpace(b), ".")
	return a != "" && strings.EqualFold(a, b)
}

// localInterfaceIPs lists this machine's own addresses. Loopback interfaces are
// skipped on purpose: 127.0.0.1 is matched by isLocalHost's own loopback
// rule, which is broader (it also covers `localhost` and 127.0.1.1) and does
// not depend on which loopback aliases happen to be configured.
func localInterfaceIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, i := range ifaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.IsLinkLocalUnicast() || n.IP.IsLinkLocalMulticast() {
				continue
			}
			out = append(out, n.IP.String())
		}
	}
	return out
}

// isLocalHost reports whether this fleet entry IS the machine fleet is running
// on. It answers by ADDRESS and by NAME, and either is enough, because each
// covers the other's blind spot: a DHCP move makes a configured HostName stale
// while the alias still names the box, and an alias that is a nickname says
// nothing about the box while the address still resolves to it.
//
// Deliberately no DNS: this runs on every frame's worth of state at startup,
// and a resolver hang would stall the dashboard for a cosmetic highlight. A
// name that needs resolving simply does not match.
func isLocalHost(h sshconf.Host, me localHost) bool {
	// ssh dials the alias when the block sets no HostName, so with none the
	// alias IS the address.
	target := strings.TrimSpace(h.HostName)
	if target == "" {
		target = h.Alias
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
	} else if isBonjourTarget(target) && me.MDNS != "" {
		// A Bonjour name is a verdict, compared whole against ours and never
		// by its first label: macOS renamed us `box-10524` BECAUSE another Mac
		// answers to `box.local`, and that Mac's entry (`Host box`, or
		// `Host box.local` with no HostName) shares our hostname's short name.
		// Nor does the alias fallback below apply: mDNS answers for whoever
		// owns the name now, so a Bonjour HostName is never a stale lease.
		return sameWholeName(target, me.MDNS)
	} else if sameMachineName(target, me.Name) {
		return true
	}
	// The ALIAS is asked separately, and last. A literal HostName that did not
	// match our addresses is not a verdict: that is exactly the stale-DHCP case
	// — `Host <our-name>` with a HostName the router reassigned last week — and
	// returning false there left the operator's own machine unmarked. On a Mac
	// the alias may carry the Bonjour label (`Host box-10524`) as well.
	return sameMachineName(h.Alias, me.Name) || sameMachineName(h.Alias, me.MDNS)
}

// isBonjourTarget reports whether a name is in Bonjour's `.local` domain.
func isBonjourTarget(s string) bool {
	s = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), "."))
	return strings.HasSuffix(s, ".local")
}

// isLoopbackTarget covers both spellings of "back at this machine": a literal
// loopback address (127.0.0.0/8, ::1) and the `localhost` name, which is the
// form an ssh config usually carries and which ParseIP alone never catches.
func isLoopbackTarget(s string) bool {
	if ip := net.ParseIP(strings.TrimSpace(s)); ip != nil {
		return ip.IsLoopback()
	}
	return strings.EqualFold(shortName(s), "localhost")
}

// sameMachineName compares two host names as machines, not as strings: case
// is insignificant to DNS, and a short name and its FQDN are one host.
func sameMachineName(a, b string) bool {
	a, b = shortName(a), shortName(b)
	return a != "" && strings.EqualFold(a, b)
}

// shortName is the label before the first dot — the machine, without its
// domain.
func shortName(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '.'); i > 0 {
		s = s[:i]
	}
	return s
}
