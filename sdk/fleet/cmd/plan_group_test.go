package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/updplan"
)

// privateFacts is the case the rule exists for: a Debian-style host where
// user "ann" (1000) owns the file and group "ann" (1000) is hers alone.
func privateFacts() groupFacts {
	return groupFacts{
		GOOS:           "linux",
		AccountSources: []string{"files", "systemd"},
		GroupSources:   []string{"files", "systemd"},
		UID:            1000, GID: 1000,
		OwnerName: "ann", OwnerPrimaryGID: 1000,
		GroupName: "ann",
		PrimaryOf: []string{"ann"},
	}
}

func TestPrivateGroupVerdict(t *testing.T) {
	cases := []struct {
		name   string
		change func(*groupFacts)
		ok     bool
		why    string // a substring of the reason, when refused
	}{
		{"the owner's own private group", func(*groupFacts) {}, true, ""},
		{"the owner listed as a member of her own group", func(f *groupFacts) { f.Members = []string{"ann"} }, true, ""},
		{"files only", func(f *groupFacts) { f.AccountSources, f.GroupSources = []string{"files"}, []string{"files"} }, true, ""},

		{"macOS, where staff is everybody", func(f *groupFacts) { f.GOOS = "darwin" }, false, "only verified on Linux"},
		{"another platform", func(f *groupFacts) { f.GOOS = "freebsd" }, false, "only verified on Linux"},
		{"nsswitch.conf unreadable", func(f *groupFacts) { f.NSSErr = errors.New("no such file") }, false, "cannot tell where accounts come from"},
		{"accounts from LDAP", func(f *groupFacts) { f.AccountSources = []string{"files", "ldap"} }, false, "accounts cannot all be listed"},
		{"groups from sssd", func(f *groupFacts) { f.GroupSources = []string{"files", "sss"} }, false, "accounts cannot all be listed"},
		{"no account source named", func(f *groupFacts) { f.AccountSources = nil }, false, "names no source"},
		{"no group source named", func(f *groupFacts) { f.GroupSources = nil }, false, "names no source"},
		{"the account listing failed", func(f *groupFacts) { f.OwnerErr = errors.New("getent: exit status 1") }, false, "cannot look up the owner"},
		{"the owner uid has no entry", func(f *groupFacts) { f.OwnerErr = errors.New("no account entry") }, false, "cannot look up the owner, uid 1000"},
		{"the gid has no group entry", func(f *groupFacts) { f.GroupErr = errors.New("getent: exit status 2") }, false, "cannot look up the group, gid 1000"},
		{"a shared group, not her primary one", func(f *groupFacts) { f.GID, f.GroupName = 100, "users" }, false, "group users is not ann's primary group"},
		{"her group gained a member", func(f *groupFacts) { f.Members = []string{"bob"} }, false, "group ann has other members (bob)"},
		{"two members, named in order", func(f *groupFacts) { f.Members = []string{"zed", "ann", "bob", "bob"} }, false, "other members (bob, zed)"},
		{"another account has it as primary group", func(f *groupFacts) { f.PrimaryOf = []string{"ann", "svc"} }, false, "also the primary group of svc"},
		{"root's group with a member", func(f *groupFacts) {
			f.UID, f.GID, f.OwnerName, f.OwnerPrimaryGID, f.GroupName = 0, 0, "root", 0, "root"
			f.PrimaryOf, f.Members = []string{"root"}, []string{"ops"}
		}, false, "group root has other members (ops)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := privateFacts()
			c.change(&f)
			ok, why := privateGroupVerdict(f)
			if ok != c.ok {
				t.Fatalf("ok = %v (%q), want %v", ok, why, c.ok)
			}
			if !c.ok && !strings.Contains(why, c.why) {
				t.Fatalf("why = %q, want it to contain %q", why, c.why)
			}
			if c.ok && why != "" {
				t.Fatalf("an accepted group gave a reason: %q", why)
			}
		})
	}
}

func TestNSSSources(t *testing.T) {
	conf := "# comment\n" +
		dbAccounts + ":   files systemd # trailing\n" +
		dbGroups + ":\tfiles [NOTFOUND=return] SSS\n" +
		"shadow: files\n" +
		"not a line\n"
	accounts, groups := nssSources(conf)
	if want := []string{"files", "systemd"}; !reflect.DeepEqual(accounts, want) {
		t.Errorf("accounts = %v, want %v", accounts, want)
	}
	// The action item is dropped and the source is lower-cased; sss stays, so
	// the verdict refuses it.
	if want := []string{"files", "sss"}; !reflect.DeepEqual(groups, want) {
		t.Errorf("groups = %v, want %v", groups, want)
	}
	if a, g := nssSources("hosts: files dns\n"); a != nil || g != nil {
		t.Errorf("a file without the two lines gave %v, %v", a, g)
	}
	if a, _ := nssSources(dbAccounts + ": files [ NOTFOUND=return ] ldap\n"); !reflect.DeepEqual(a, []string{"files", "ldap"}) {
		t.Errorf("a spaced action item: accounts = %v", a)
	}
}

func TestParseAccounts(t *testing.T) {
	listing := "root:x:0:0:root:/root:/bin/sh\n" +
		"ann:x:1000:1000::/home/ann:/bin/sh\n" +
		"svc:x:990:1000::/nonexistent:/usr/sbin/nologin\n" +
		"bob:x:1001:1001::/home/bob:/bin/sh\n"
	owner, gid, primaryOf, err := parseAccounts(listing, 1000, 1000)
	if err != nil || owner != "ann" || gid != 1000 || !reflect.DeepEqual(primaryOf, []string{"ann", "svc"}) {
		t.Fatalf("got (%q, %d, %v, %v)", owner, gid, primaryOf, err)
	}
	for name, bad := range map[string]string{
		"no entry for the uid":       "root:x:0:0::/root:/bin/sh\n",
		"a short line":               "ann:x:1000:1000::/home/ann:/bin/sh\nbroken\n",
		"a uid that is not a number": "ann:x:abc:1000::/h:/s\n",
		"a gid that is not a number": "ann:x:1000:abc::/h:/s\n",
		"an empty name":              ":x:1000:1000::/h:/s\n",
		"two names for the uid":      "ann:x:1000:1000::/h:/s\nann2:x:1000:1000::/h:/s\n",
		"nothing at all":             "",
	} {
		if _, _, _, err := parseAccounts(bad, 1000, 1000); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestParseGroup(t *testing.T) {
	name, members, err := parseGroup("ann:x:1000:\n", 1000)
	if err != nil || name != "ann" || len(members) != 0 {
		t.Fatalf("got (%q, %v, %v)", name, members, err)
	}
	if _, members, _ := parseGroup("dev:x:1000:ann, bob\n", 1000); !reflect.DeepEqual(members, []string{"ann", "bob"}) {
		t.Fatalf("members = %v", members)
	}
	for name, bad := range map[string]string{
		"no entry":         "",
		"two entries":      "ann:x:1000:\nann:x:1000:bob\n",
		"too few fields":   "ann:x:1000\n",
		"another gid":      "ann:x:1001:\n",
		"gid not a number": "ann:x:abc:\n",
		"an empty name":    ":x:1000:\n",
	} {
		if _, _, err := parseGroup(bad, 1000); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// groupSays swaps the host lookup for a fixed answer and counts the calls.
func groupSays(t *testing.T, ok bool, why string) *int {
	t.Helper()
	calls := 0
	old := groupWriteIsOwnerOnly
	groupWriteIsOwnerOnly = func(os.FileInfo) (bool, string) { calls++; return ok, why }
	t.Cleanup(func() { groupWriteIsOwnerOnly = old })
	return &calls
}

func planAt(t *testing.T, mode os.FileMode) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "fleet.yaml")
	must(t, os.WriteFile(file, []byte(updplan.DefaultYAML), 0o600))
	must(t, os.Chmod(file, mode)) // Chmod is not filtered by the umask
	return file
}

func TestPlanFileGroupWritableLoadsForAPrivateGroup(t *testing.T) {
	calls := groupSays(t, true, "")
	if _, err := readPlanFile(planAt(t, 0o664), ""); err != nil {
		t.Fatalf("a 664 plan in the owner's private group was refused: %v", err)
	}
	if *calls != 1 {
		t.Fatalf("the group was checked %d times, want 1", *calls)
	}
}

func TestPlanFileGroupWritableIsRefusedWithTheReason(t *testing.T) {
	groupSays(t, false, "group dev has other members (bob)")
	_, err := readPlanFile(planAt(t, 0o664), "")
	if err == nil {
		t.Fatal("a 664 plan in a shared group must be refused")
	}
	for _, want := range []string{"refusing a group/world-writable plan file", "-rw-rw-r--", "group dev has other members (bob)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestPlanFileWorldWritableNeverAsksAboutTheGroup(t *testing.T) {
	for _, mode := range []os.FileMode{0o666, 0o646, 0o662} {
		calls := groupSays(t, true, "")
		if _, err := readPlanFile(planAt(t, mode), ""); err == nil {
			t.Errorf("mode %v: a world-writable plan must be refused", mode)
		}
		if *calls != 0 {
			t.Errorf("mode %v: the group check ran for a world-writable file", mode)
		}
	}
}

func TestPlanFileGroupWritableStillNeedsTheOwner(t *testing.T) {
	calls := groupSays(t, true, "")
	old := checkOwner
	t.Cleanup(func() { checkOwner = old })

	checkOwner = func(os.FileInfo) (int, bool) { return os.Getuid() + 1, true }
	if _, err := readPlanFile(planAt(t, 0o664), ""); err == nil || !strings.Contains(err.Error(), "not owned by the current user") {
		t.Fatalf("someone else's 664 plan: got %v", err)
	}
	checkOwner = func(os.FileInfo) (int, bool) { return 0, false }
	if _, err := readPlanFile(planAt(t, 0o664), ""); err == nil || !strings.Contains(err.Error(), "could not verify file ownership") {
		t.Fatalf("an unverifiable owner: got %v", err)
	}
	if *calls != 0 {
		t.Fatalf("the group check ran before the owner check passed (%d calls)", *calls)
	}
}

func TestPlanFileOwnerOnlyModeNeverAsksAboutTheGroup(t *testing.T) {
	calls := groupSays(t, false, "must not be consulted")
	if _, err := readPlanFile(planAt(t, 0o644), ""); err != nil {
		t.Fatalf("a 644 plan was refused: %v", err)
	}
	if *calls != 0 {
		t.Fatal("the group check ran for a file that is not group-writable")
	}
}

// vault.yaml chooses where keys are stored and is never tracked by git, so
// it keeps the strict rule: group write is refused whatever the group is.
func TestVaultConfigStaysStrictAboutGroupWrite(t *testing.T) {
	calls := groupSays(t, true, "")
	p := writeVaultYAML(t, "provider: op\n", 0o664)
	if _, _, err := loadVaultConfig(p); err == nil {
		t.Fatal("a group-writable vault.yaml must be refused")
	}
	if *calls != 0 {
		t.Fatal("vault.yaml consulted the private-group rule")
	}
}
