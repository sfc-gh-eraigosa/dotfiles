package herdrmach

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// F1a: the captured herdr output parses into one fully populated Machine.
func TestParseCapturedMachineList(t *testing.T) {
	b, err := os.ReadFile("testdata/machine-list.json")
	if err != nil {
		t.Fatal(err)
	}
	ms, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	want := []Machine{{
		ID: "eb4c99883c148f76937cc8bdfd81d539", Label: "bigbox", Target: "bigbox",
		Session: "default", Enabled: true, Selected: false,
	}}
	if !reflect.DeepEqual(ms, want) {
		t.Fatalf("got %+v\nwant %+v", ms, want)
	}

	empty, err := Parse([]byte("[]"))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty array: got %#v, %v; want empty non-nil slice, nil", empty, err)
	}
}

// F1b: new fields are tolerated; anything that is not an array is an error,
// never an empty list that would read as "nothing saved".
func TestParseRejectsNonArrayAndToleratesNewFields(t *testing.T) {
	ms, err := Parse([]byte(`[{"target":"a","color":"red"}]`))
	if err != nil || len(ms) != 1 || ms[0].Target != "a" {
		t.Fatalf("unknown field: got %+v, %v", ms, err)
	}
	for _, bad := range []string{`{"error":"no server"}`, `"no server running"`, ``, `null`} {
		if ms, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%q) = %+v, nil; want an error", bad, ms)
		}
	}
}

type fakeRunner struct {
	out  []byte
	err  error
	argv []string
}

func (f *fakeRunner) Output(_ context.Context, argv []string) ([]byte, error) {
	f.argv = argv
	return f.out, f.err
}

// F1c: a runner failure is returned with the argv named, never as an empty list.
func TestListSurfacesRunnerErrors(t *testing.T) {
	f := &fakeRunner{err: errors.New("exit status 7")}
	ms, err := List(context.Background(), f)
	if err == nil || ms != nil {
		t.Fatalf("got %+v, %v; want nil, error", ms, err)
	}
	if !strings.Contains(err.Error(), "herdr machine list --json") || !strings.Contains(err.Error(), "exit status 7") {
		t.Fatalf("error %q should name the argv and the cause", err)
	}

	f = &fakeRunner{out: []byte(`[{"target":"a"}]`)}
	ms, err = List(context.Background(), f)
	if err != nil || len(ms) != 1 {
		t.Fatalf("got %+v, %v", ms, err)
	}
	if want := []string{"herdr", "machine", "list", "--json"}; !reflect.DeepEqual(f.argv, want) {
		t.Fatalf("argv %q, want %q", f.argv, want)
	}

	f = &fakeRunner{out: []byte(`oops`)}
	if _, err := List(context.Background(), f); err == nil {
		t.Fatal("unparseable output must be an error")
	}
}

// F2a: a host is saved when a machine targets it, whatever its label.
func TestSavedMatchesTargetNotLabel(t *testing.T) {
	ms := []Machine{{ID: "1", Label: "renamed", Target: "a"}, {ID: "2", Label: "c", Target: "b"}}
	if m, ok := Saved(ms, "a"); !ok || m.ID != "1" {
		t.Fatalf("Saved(a) = %+v, %v", m, ok)
	}
	if _, ok := Saved(ms, "c"); ok {
		t.Fatal("matched on label")
	}
	if _, ok := Saved(nil, "a"); ok {
		t.Fatal("matched in an empty list")
	}
}

// F3a: the alias is one inert argv element; no shell is ever involved.
func TestAddArgvIsInertToMetacharacters(t *testing.T) {
	alias := "x; rm -rf ~"
	got := AddArgv(alias)
	want := []string{"herdr", "machine", "add", alias, "--label", alias}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for _, a := range got {
		if a == "sh" || a == "-c" {
			t.Fatalf("argv goes through a shell: %q", got)
		}
	}
}

// The probe must carry the exact marker install_herdr.sh writes; if the two
// drift apart every disabled host reads as enabled again.
func TestServerOffProbeCarriesTheInstallersMarker(t *testing.T) {
	script, err := os.ReadFile("../../../../opt/scripts/system/install_herdr.sh")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("install_herdr.sh is not beside this module (built outside the dotfiles tree)")
	}
	if err != nil {
		t.Fatalf("install_herdr.sh: %v", err)
	}
	if !strings.Contains(string(script), `GUARD_MARKER="`+ServerGuardMarker+`"`) {
		t.Fatalf("install_herdr.sh no longer writes the marker %q", ServerGuardMarker)
	}
	if !strings.Contains(ServerOffProbe(), `"`+ServerGuardMarker+`"`) {
		t.Fatalf("probe does not look for the marker: %s", ServerOffProbe())
	}
	if strings.ContainsAny(ServerGuardMarker, "'\"$`\\") {
		t.Fatal("the marker must stay free of shell metacharacters; the probe sits inside single and double quotes")
	}
}

func TestParseServerOff(t *testing.T) {
	for _, c := range []struct {
		name, out  string
		off, known bool
	}{
		{"off", "herdr-server=off\n", true, true},
		{"on", "herdr-server=on\n", false, true},
		{"after a login banner", "Welcome to the box\n  herdr-server=off  \n", true, true},
		{"empty", "", false, false},
		{"banner only", "Welcome to the box\n", false, false},
	} {
		off, known := ParseServerOff(c.out)
		if off != c.off || known != c.known {
			t.Errorf("%s: got off=%v known=%v, want off=%v known=%v", c.name, off, known, c.off, c.known)
		}
	}
}

// The probe is real shell: run it against a home with a guard, a link and nothing.
func TestServerOffProbeRunsUnderSh(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	run := func(home string) string {
		c := exec.Command(sh, "-c", ServerOffProbe())
		c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		out, err := c.Output()
		if err != nil {
			t.Fatalf("probe failed: %v", err)
		}
		return string(out)
	}
	guarded, plain, bare := t.TempDir(), t.TempDir(), t.TempDir()
	for _, h := range []string{guarded, plain} {
		if err := os.MkdirAll(filepath.Join(h, ".local", "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(guarded, ".local", "bin", "herdr"), []byte("#!/bin/sh\n# "+ServerGuardMarker+" (x)\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plain, ".local", "bin", "herdr"), []byte("\x7fELF not a guard"), 0o755); err != nil {
		t.Fatal(err)
	}
	// a LINK to a file with the marker is not the installer's guard (is_remote_guard)
	linked := t.TempDir()
	if err := os.MkdirAll(filepath.Join(linked, ".local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(guarded, ".local", "bin", "herdr"), filepath.Join(linked, ".local", "bin", "herdr")); err != nil {
		t.Fatal(err)
	}
	for home, want := range map[string]bool{guarded: true, plain: false, bare: false, linked: false} {
		off, known := ParseServerOff(run(home))
		if !known || off != want {
			t.Errorf("home %s: off=%v known=%v, want off=%v known=true", home, off, known, want)
		}
	}
}
