package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/herdrmach"
	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/sshconf"
)

type fakeHerdrList struct {
	out   string
	err   error
	calls int
}

func (f *fakeHerdrList) Output(context.Context, []string) ([]byte, error) {
	f.calls++
	return []byte(f.out), f.err
}

// syncFixture: "me" is this machine, "saved" is already a herdr machine,
// "fresh" is not, and "other" is in ssh config but not in the fleet.
func syncFixture(tty bool) (herdrSyncDeps, *fakeHerdrList, *[][]string) {
	list := &fakeHerdrList{out: `[{"id":"1","label":"renamed","target":"saved"}]`}
	var adds [][]string
	d := herdrSyncDeps{
		allHosts: func() ([]sshconf.Host, error) {
			return []sshconf.Host{
				{Alias: "me", HostName: "10.0.0.1", Fleet: true},
				{Alias: "saved", HostName: "10.0.0.2", Fleet: true},
				{Alias: "fresh", HostName: "10.0.0.3", Fleet: true},
				{Alias: "other", HostName: "10.0.0.4"},
			}, nil
		},
		local:    func() localHost { return localHost{Name: "me-box", IPs: []string{"10.0.0.1"}} },
		herdrBin: func() string { return "/opt/herdr" },
		list:     func(string) herdrmach.Runner { return list },
		tty:      func() bool { return tty },
		add: func(argv []string) error {
			adds = append(adds, argv)
			return nil
		},
	}
	return d, list, &adds
}

// F5a: --dry-run prints the add command for the one unsaved, non-local host
// and runs nothing.
func TestSyncDryRun(t *testing.T) {
	d, _, adds := syncFixture(true)
	var out bytes.Buffer
	if err := runHerdrSync(context.Background(), d, nil, true, false, &out); err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if len(*adds) != 0 {
		t.Fatalf("dry-run executed %q", *adds)
	}
	got := out.String()
	if strings.Count(got, "herdr machine add") != 1 || !strings.Contains(got, "herdr machine add fresh --label fresh") {
		t.Fatalf("want exactly one add line, for fresh:\n%s", got)
	}
	if strings.Contains(got, "me ") || strings.Contains(got, "other") {
		t.Fatalf("the local host and non-fleet hosts are not part of the default set:\n%s", got)
	}
	if !strings.Contains(got, "already") {
		t.Fatalf("the saved host should be reported as already:\n%s", got)
	}
}

// F5b: with no TTY, an unsaved host is not attempted; the output names the
// command to run and the exit is non-zero.
func TestSyncWithoutTTYReportsNeedsApproval(t *testing.T) {
	d, _, adds := syncFixture(false)
	var out bytes.Buffer
	err := runHerdrSync(context.Background(), d, nil, false, false, &out)
	var ee exitError
	if !errors.As(err, &ee) || ee.code == 0 {
		t.Fatalf("want a non-zero exitError, got %v", err)
	}
	if len(*adds) != 0 {
		t.Fatalf("ran machine add without a TTY: %q", *adds)
	}
	if got := out.String(); !strings.Contains(got, "needs-approval") || !strings.Contains(got, "herdr machine add fresh --label fresh") {
		t.Fatalf("output must say needs-approval and name the command:\n%s", got)
	}
}

// With a TTY, unsaved hosts are added through the resolved local binary;
// one failure does not stop the rest, and makes the exit non-zero.
func TestSyncAddsWithTTYAndKeepsGoingAfterAFailure(t *testing.T) {
	d, list, adds := syncFixture(true)
	d.allHosts = func() ([]sshconf.Host, error) {
		return []sshconf.Host{
			{Alias: "bad", Fleet: true}, {Alias: "fresh", Fleet: true}, {Alias: "saved", Fleet: true},
		}, nil
	}
	inner := d.add
	d.add = func(argv []string) error {
		_ = inner(argv)
		if argv[3] == "bad" {
			return errors.New("exit status 1")
		}
		return nil
	}
	var out bytes.Buffer
	err := runHerdrSync(context.Background(), d, nil, false, true, &out)
	var ee exitError
	if !errors.As(err, &ee) {
		t.Fatalf("one failed host must make the exit non-zero, got %v", err)
	}
	want := [][]string{
		{"/opt/herdr", "machine", "add", "bad", "--label", "bad"},
		{"/opt/herdr", "machine", "add", "fresh", "--label", "fresh"},
	}
	if !reflect.DeepEqual(*adds, want) {
		t.Fatalf("adds %q, want %q", *adds, want)
	}
	if list.calls != 1 {
		t.Fatalf("machine list ran %d times, want once", list.calls)
	}
	var rows []herdrSyncResult
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatalf("json: %v\n%s", err, out.String())
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Host] = r.Result
	}
	if !reflect.DeepEqual(got, map[string]string{"bad": "failed", "fresh": "saved", "saved": "already"}) {
		t.Fatalf("results %v", got)
	}
}

// F5c: --json is an array of {host,result,detail}; explicit hosts limit the
// set; an unknown alias is failed with "not in ssh config"; naming this
// machine is failed too.
func TestSyncJSONShapeAndExplicitHosts(t *testing.T) {
	d, _, adds := syncFixture(true)
	var out bytes.Buffer
	err := runHerdrSync(context.Background(), d, []string{"saved", "nope", "me", "other"}, false, true, &out)
	if err == nil {
		t.Fatal("an unknown alias must make the exit non-zero")
	}
	var raw []map[string]any
	if err := json.Unmarshal(out.Bytes(), &raw); err != nil {
		t.Fatalf("json: %v\n%s", err, out.String())
	}
	if len(raw) != 4 {
		t.Fatalf("want 4 rows, got %d: %v", len(raw), raw)
	}
	for _, r := range raw {
		if len(r) != 3 || r["host"] == nil || r["result"] == nil || r["detail"] == nil {
			t.Fatalf("row shape %v, want exactly host/result/detail", r)
		}
	}
	byHost := map[string]map[string]any{}
	for _, r := range raw {
		byHost[r["host"].(string)] = r
	}
	if byHost["saved"]["result"] != "already" {
		t.Errorf("saved: %v", byHost["saved"])
	}
	if byHost["nope"]["result"] != "failed" || !strings.Contains(byHost["nope"]["detail"].(string), "not in ssh config") {
		t.Errorf("nope: %v", byHost["nope"])
	}
	if byHost["me"]["result"] != "failed" || !strings.Contains(byHost["me"]["detail"].(string), "this machine") {
		t.Errorf("me: %v", byHost["me"])
	}
	// A named host outside the fleet is still honoured: naming it is consent.
	if byHost["other"]["result"] != "saved" {
		t.Errorf("other: %v", byHost["other"])
	}
	if len(*adds) != 1 || (*adds)[0][3] != "other" {
		t.Errorf("adds %q, want only other", *adds)
	}
}

// No local herdr is an error before anything is listed or added.
func TestSyncWithoutLocalHerdrIsAnError(t *testing.T) {
	d, list, adds := syncFixture(true)
	d.herdrBin = func() string { return "" }
	err := runHerdrSync(context.Background(), d, nil, false, false, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "herdr is not installed here") {
		t.Fatalf("got %v", err)
	}
	if list.calls != 0 || len(*adds) != 0 {
		t.Fatal("touched herdr without a binary")
	}
}

// If the saved machines cannot be read, nothing is added: a duplicate add
// would prompt, and we cannot tell what is saved.
func TestSyncRefusesWhenMachineListFails(t *testing.T) {
	d, list, adds := syncFixture(true)
	list.err = errors.New("exit status 7")
	err := runHerdrSync(context.Background(), d, nil, false, false, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "exit status 7") {
		t.Fatalf("got %v", err)
	}
	if len(*adds) != 0 {
		t.Fatalf("added without knowing what is saved: %q", *adds)
	}
}

// The command is wired under `fleet herdr sync` with --dry-run.
func TestHerdrSyncCommandIsRegistered(t *testing.T) {
	c, _, err := rootCmd.Find([]string{"herdr", "sync"})
	if err != nil || c.Name() != "sync" || c.Parent().Name() != "herdr" {
		t.Fatalf("fleet herdr sync not registered: %v %v", c, err)
	}
	if c.Flags().Lookup("dry-run") == nil {
		t.Fatal("--dry-run missing")
	}
}

// A host named twice is synced once: the saved list is read once, so a
// second pass would run machine add again and herdr would prompt again.
func TestSyncDedupesRepeatedHostNames(t *testing.T) {
	d, _, adds := syncFixture(true)
	var out bytes.Buffer
	if err := runHerdrSync(context.Background(), d, []string{"fresh", "fresh"}, false, true, &out); err != nil {
		t.Fatal(err)
	}
	if len(*adds) != 1 {
		t.Fatalf("adds %q, want one", *adds)
	}
	var rows []herdrSyncResult
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("rows %v, %v; want one", rows, err)
	}
}

// With nothing to add, herdr is not asked at all, so a down herdr server
// cannot hide the per-host failures already known.
func TestSyncSkipsMachineListWhenNothingToSync(t *testing.T) {
	d, list, _ := syncFixture(true)
	list.err = errors.New("no server")
	var out bytes.Buffer
	err := runHerdrSync(context.Background(), d, []string{"nope"}, false, false, &out)
	var ee exitError
	if !errors.As(err, &ee) {
		t.Fatalf("want exitError, got %v", err)
	}
	if list.calls != 0 {
		t.Fatal("listed machines with no host to sync")
	}
	if !strings.Contains(out.String(), "not in ssh config") {
		t.Fatalf("the unknown host must still be reported:\n%s", out.String())
	}
}

// A saved machine without a label is described by its target.
func TestSyncAlreadyDetailFallsBackToTarget(t *testing.T) {
	d, list, _ := syncFixture(true)
	list.out = `[{"id":"1","label":"","target":"saved"}]`
	var out bytes.Buffer
	_ = runHerdrSync(context.Background(), d, []string{"saved"}, false, false, &out)
	if !strings.Contains(out.String(), "saved as saved") {
		t.Fatalf("got:\n%s", out.String())
	}
}

// A host whose operator turned its herdr server off is reported as disabled:
// never added, never a failure, with or without a terminal, and in a dry run.
func TestSyncLeavesAHostWithItsServerTurnedOffAlone(t *testing.T) {
	for _, c := range []struct {
		name        string
		tty, dryRun bool
	}{{"with a terminal", true, false}, {"without a terminal", false, false}, {"dry run", true, true}} {
		d, _, adds := syncFixture(c.tty)
		var (
			mu    sync.Mutex // hosts are asked concurrently
			asked []string
		)
		d.serverOff = func(_ context.Context, alias string) (bool, bool) {
			mu.Lock()
			asked = append(asked, alias)
			mu.Unlock()
			return alias == "fresh", true
		}
		var out bytes.Buffer
		if err := runHerdrSync(context.Background(), d, nil, c.dryRun, false, &out); err != nil {
			t.Fatalf("%s: a disabled host must not fail the sync: %v\n%s", c.name, err, out.String())
		}
		if len(*adds) != 0 {
			t.Fatalf("%s: ran machine add for a disabled host: %q", c.name, *adds)
		}
		got := out.String()
		if !strings.Contains(got, "fresh") || !strings.Contains(got, herdrDisabled) || !strings.Contains(got, "guard is in place") || !strings.Contains(got, "herdr.server.enabled=false") {
			t.Fatalf("%s: output must report fresh as disabled and name the flag:\n%s", c.name, got)
		}
		if strings.Contains(got, "herdr machine add") {
			t.Fatalf("%s: no add command may be suggested for a disabled host:\n%s", c.name, got)
		}
		// only the host that would be added is asked: not this machine, not
		// one outside the fleet, not one already saved (no ssh for those)
		sort.Strings(asked)
		if strings.Join(asked, ",") != "fresh" {
			t.Fatalf("%s: probed %q, want only fresh", c.name, asked)
		}
	}
}

// A host that does not answer the question is treated as before: the add is
// attempted (or its command printed), never silently skipped.
func TestSyncAddsWhenTheServerStateIsUnknown(t *testing.T) {
	d, _, adds := syncFixture(true)
	d.serverOff = func(context.Context, string) (bool, bool) { return true, false } // "off" but not known: must be ignored
	var out bytes.Buffer
	if err := runHerdrSync(context.Background(), d, nil, false, false, &out); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	if len(*adds) != 1 || (*adds)[0][3] != "fresh" {
		t.Fatalf("an unanswered probe must not stop the add, got %q", *adds)
	}
	d, _, adds = syncFixture(true)
	d.serverOff = nil // a caller with no probe behaves as before
	if err := runHerdrSync(context.Background(), d, nil, false, false, &out); err != nil || len(*adds) != 1 {
		t.Fatalf("no probe: err=%v adds=%q", err, *adds)
	}
}

// Naming a disabled host is still answered with "disabled", and --json carries it.
func TestSyncNamedDisabledHostInJSON(t *testing.T) {
	d, _, adds := syncFixture(true)
	d.serverOff = func(context.Context, string) (bool, bool) { return true, true }
	var out bytes.Buffer
	if err := runHerdrSync(context.Background(), d, []string{"fresh"}, false, true, &out); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	var rows []herdrSyncResult
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatalf("json: %v\n%s", err, out.String())
	}
	if len(rows) != 1 || rows[0].Host != "fresh" || rows[0].Result != herdrDisabled || len(*adds) != 0 {
		t.Fatalf("rows=%+v adds=%q", rows, *adds)
	}
}

// Many hosts are asked a few at a time, never all at once, and a cancelled
// sync (ctrl-c) reaches the questions still out.
func TestSyncAsksAFewHostsAtATimeAndPassesItsContext(t *testing.T) {
	d, _, _ := syncFixture(true)
	var hosts []sshconf.Host
	for i := 0; i < 3*herdrProbeJobs; i++ {
		hosts = append(hosts, sshconf.Host{Alias: fmt.Sprintf("h%02d", i), Fleet: true})
	}
	d.allHosts = func() ([]sshconf.Host, error) { return hosts, nil }
	type key struct{}
	ctx := context.WithValue(context.Background(), key{}, "the sync's own context")
	var (
		mu           sync.Mutex
		now, highest int
		wrongCtx     bool
	)
	d.serverOff = func(c context.Context, _ string) (bool, bool) {
		mu.Lock()
		now++
		if now > highest {
			highest = now
		}
		if c.Value(key{}) == nil {
			wrongCtx = true
		}
		mu.Unlock()
		time.Sleep(2 * time.Millisecond)
		mu.Lock()
		now--
		mu.Unlock()
		return true, true
	}
	var out bytes.Buffer
	if err := runHerdrSync(ctx, d, nil, true, false, &out); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	if highest > herdrProbeJobs {
		t.Fatalf("%d hosts were asked at once, the bound is %d", highest, herdrProbeJobs)
	}
	if wrongCtx {
		t.Fatal("a probe did not get the sync's context, so ctrl-c could not reach it")
	}
	if got := strings.Count(out.String(), herdrDisabled); got != len(hosts) {
		t.Fatalf("want every host reported disabled, got %d of %d:\n%s", got, len(hosts), out.String())
	}
}
