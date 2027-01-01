package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A plan file is executable config, so loadPlan refuses one that anybody but
// its owner can write. Under umask 002 (the default where every user has a
// private group: Debian, Ubuntu, Raspberry Pi OS) git writes a tracked plan
// 664 at every clone and at every pull that changes it, and git cannot store
// the group-write bit, so `chmod g-w` never sticks.
//
// Group write is no wider than owner-only exactly when the file's group has
// one member, the owner. This file proves that, and refuses whenever it
// cannot. The rule, all of which must hold:
//
//  1. the host is Linux (the only place fleet knows how to list accounts);
//  2. every account and group comes from a source that can be listed in full
//     (the account and group lines of nsswitch.conf name only `files` and
//     `systemd`);
//  3. the file's group is its owner's primary group;
//  4. that group has an entry, and no member other than the owner;
//  5. no other account has it as its primary group.
//
// World write is never accepted, and the owner must still be the current
// user: both are checked by readPlanFile around this. Nothing is cached, so a
// group that gains a member is refused at the next load.
//
// Limits, stated so nobody reads more into it: a process that runs with this
// gid without being a member (a setgid binary, a service with Group=) is not
// seen here; making either takes the owner or root. Parent directories are
// not checked, as before.

// The two nsswitch.conf databases the rule reads, and getent's names for them.
const (
	dbAccounts = "passwd"
	dbGroups   = "group"
)

// groupFacts is everything the rule reads, gathered once per check so the
// decision itself is a pure function a test can drive.
type groupFacts struct {
	GOOS string

	// nsswitch.conf sources; NSSErr when the file could not be read.
	AccountSources []string
	GroupSources   []string
	NSSErr         error

	UID, GID int

	// The owner's account; OwnerErr when uid has no entry or the listing failed.
	OwnerName       string
	OwnerPrimaryGID int
	OwnerErr        error

	// The file's group; GroupErr when gid has no entry or the lookup failed.
	GroupName string
	Members   []string // supplementary members named in the group entry
	GroupErr  error

	// Accounts whose primary gid is GID, the owner included.
	PrimaryOf []string
}

// listableSources are the NSS sources whose accounts `getent` lists in full.
// A directory service (ldap, sss, winbind, nis) may hold accounts it will not
// enumerate, so one of those means "cannot prove", not "nobody else".
var listableSources = map[string]bool{"files": true, "systemd": true}

// privateGroupVerdict applies the rule. ok is true only when group write on
// the file is provably the owner's alone; otherwise why says what could not
// be shown, in words fit for the refusal message.
func privateGroupVerdict(f groupFacts) (ok bool, why string) {
	if f.GOOS != "linux" {
		return false, "a private group is only verified on Linux"
	}
	if f.NSSErr != nil {
		return false, fmt.Sprintf("cannot tell where accounts come from (%v)", f.NSSErr)
	}
	for _, kind := range []struct {
		db   string
		srcs []string
	}{{dbAccounts, f.AccountSources}, {dbGroups, f.GroupSources}} {
		if len(kind.srcs) == 0 {
			return false, fmt.Sprintf("nsswitch.conf names no source for %s", kind.db)
		}
		for _, s := range kind.srcs {
			if !listableSources[s] {
				return false, fmt.Sprintf("accounts cannot all be listed here (nsswitch.conf %s uses %s)", kind.db, strings.Join(kind.srcs, " "))
			}
		}
	}
	if f.OwnerErr != nil {
		return false, fmt.Sprintf("cannot look up the owner, uid %d (%v)", f.UID, f.OwnerErr)
	}
	if f.GroupErr != nil {
		return false, fmt.Sprintf("cannot look up the group, gid %d (%v)", f.GID, f.GroupErr)
	}
	if f.OwnerPrimaryGID != f.GID {
		return false, fmt.Sprintf("group %s is not %s's primary group", f.GroupName, f.OwnerName)
	}
	if others := without(f.Members, f.OwnerName); len(others) > 0 {
		return false, fmt.Sprintf("group %s has other members (%s)", f.GroupName, strings.Join(others, ", "))
	}
	if others := without(f.PrimaryOf, f.OwnerName); len(others) > 0 {
		return false, fmt.Sprintf("group %s is also the primary group of %s", f.GroupName, strings.Join(others, ", "))
	}
	return true, ""
}

// without returns the distinct names in list other than self, sorted.
func without(list []string, self string) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range list {
		if n == "" || n == self || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// groupWriteIsOwnerOnly reports whether fi's group-write bit gives write to
// nobody but its owner. It is a var so a test does not depend on the host's
// accounts.
var groupWriteIsOwnerOnly = func(fi os.FileInfo) (bool, string) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return false, "cannot read the file's group on this platform"
	}
	return privateGroupVerdict(gatherGroupFacts(int(st.Uid), int(st.Gid)))
}

const (
	nsswitchPath = "/etc/nsswitch.conf"
	// An absolute path: a getent found on PATH could say anything.
	getentPath = "/usr/bin/getent"
)

// gatherGroupFacts reads the host. Every failure lands in an *Err field, and
// privateGroupVerdict turns any of them into a refusal.
func gatherGroupFacts(uid, gid int) groupFacts {
	f := groupFacts{GOOS: runtime.GOOS, UID: uid, GID: gid}
	if f.GOOS != "linux" {
		return f
	}
	data, err := os.ReadFile(nsswitchPath)
	if err != nil {
		f.NSSErr = err
		return f
	}
	f.AccountSources, f.GroupSources = nssSources(string(data))

	accounts, err := getent(dbAccounts)
	if err != nil {
		f.OwnerErr = err
	} else {
		f.OwnerName, f.OwnerPrimaryGID, f.PrimaryOf, f.OwnerErr = parseAccounts(accounts, uid, gid)
	}
	entry, err := getent(dbGroups, strconv.Itoa(gid))
	if err != nil {
		f.GroupErr = err
	} else {
		f.GroupName, f.Members, f.GroupErr = parseGroup(entry, gid)
	}
	return f
}

// getent runs the system's getent with nothing inherited from the caller.
func getent(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, getentPath, args...) // #nosec G204 -- fixed binary; args are a database name and gid digits
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("getent %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// nssSources returns the sources nsswitch.conf names for accounts and for
// groups, without the `[STATUS=action]` items between them.
func nssSources(conf string) (accounts, groups []string) {
	sc := bufio.NewScanner(strings.NewReader(conf))
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		db, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		var srcs []string
		inAction := false
		for _, w := range strings.Fields(rest) {
			switch {
			case inAction:
				inAction = !strings.HasSuffix(w, "]")
			case strings.HasPrefix(w, "["):
				inAction = !strings.HasSuffix(w, "]")
			default:
				srcs = append(srcs, strings.ToLower(w))
			}
		}
		switch strings.TrimSpace(db) {
		case dbAccounts:
			accounts = srcs
		case dbGroups:
			groups = srcs
		}
	}
	return accounts, groups
}

// parseAccounts reads the full account listing: the owner's name and primary
// gid, and every account whose primary gid is gid. A line it cannot read is
// an error, because a skipped account is one that could share the group.
func parseAccounts(out string, uid, gid int) (owner string, ownerGID int, primaryOf []string, err error) {
	found := false
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		p := strings.Split(line, ":")
		if len(p) < 4 {
			return "", 0, nil, errors.New("unreadable account entry")
		}
		u, uerr := strconv.Atoi(p[2])
		g, gerr := strconv.Atoi(p[3])
		if uerr != nil || gerr != nil || p[0] == "" {
			return "", 0, nil, errors.New("unreadable account entry")
		}
		switch {
		case u == uid && !found:
			owner, ownerGID, found = p[0], g, true
		case u == uid && p[0] != owner:
			// A second name for one uid is the same account as far as file
			// access goes, but it is not something to reason about here.
			return "", 0, nil, fmt.Errorf("uid %d has more than one name", uid)
		}
		if g == gid {
			primaryOf = append(primaryOf, p[0])
		}
	}
	if !found {
		return "", 0, nil, errors.New("no account entry")
	}
	return owner, ownerGID, primaryOf, nil
}

// parseGroup reads the one line `getent group <gid>` prints: four fields
// split by colons, the name first, the gid third, the member list last.
func parseGroup(out string, gid int) (name string, members []string, err error) {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 1 || lines[0] == "" {
		return "", nil, errors.New("no single group entry")
	}
	p := strings.Split(lines[0], ":")
	if len(p) != 4 || p[0] == "" {
		return "", nil, errors.New("unreadable group entry")
	}
	if g, gerr := strconv.Atoi(p[2]); gerr != nil || g != gid {
		return "", nil, errors.New("group entry is for another gid")
	}
	for _, m := range strings.Split(p[3], ",") {
		if m = strings.TrimSpace(m); m != "" {
			members = append(members, m)
		}
	}
	return p[0], members, nil
}
