package cmd

import (
	"strings"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/updexec"
)

func captureOf(lines ...string) func(string) ([]byte, error) {
	return func(string) ([]byte, error) { return []byte(strings.Join(lines, "\n") + "\n"), nil }
}

// A host whose failed step was git finding no HTTPS credential over ssh gets
// one hint naming the two usual causes: it is this machine, run over ssh to
// itself where the macOS keychain is locked (#506), or it has no credential
// helper.
func TestCredentialHintOnlyForAFailedStepWithNoCredentialOverSSH(t *testing.T) {
	failed := updexec.HostReport{Host: "macbox", Output: "log", Results: []updexec.Result{
		{Step: "repo.sync", Status: updexec.Failed},
		{Step: "repo.converge", Status: updexec.DepFailed},
	}}
	ok := updexec.HostReport{Host: "macbox", Output: "log", Results: []updexec.Result{{Step: "repo.sync", Status: updexec.OK}}}
	noUser := captureOf(
		"17:17:48 === step repo.sync (sync) ===",
		"17:17:50 !! fatal: could not read Username for 'https://github.com': Device not configured",
		"17:17:50 fleet: step repo.converge dependency-failed: blocked by repo.sync",
	)
	noPassword := captureOf(
		"=== step repo.sync (sync) ===",
		"fatal: could not read Password for 'https://<user>@<host>': terminal prompts disabled",
	)
	other := captureOf("=== step repo.sync (sync) ===", "fatal: repository not found")

	h := credentialHint(failed, "", noUser)
	for _, want := range []string{"macbox", "repo.sync", "ssh -G macbox", "hostname", "LocalHostName", "keychain", "gh auth setup-git"} {
		if !strings.Contains(h, want) {
			t.Errorf("hint %q lacks %q", h, want)
		}
	}
	if credentialHint(failed, "", noPassword) == "" {
		t.Error("git's Password form is the same missing credential")
	}
	here := failed
	here.Results = []updexec.Result{{Step: "repo.sync", Status: updexec.Failed, OnWorkstation: true}}
	if credentialHint(here, "", noUser) != "" {
		t.Error("a workstation step did not go through ssh: no hint")
	}
	if credentialHint(failed, "local", noUser) != "" {
		t.Error("a host run locally did not go through ssh: no hint")
	}
	if credentialHint(ok, "", noUser) != "" {
		t.Error("a host that succeeded needs no hint")
	}
	if credentialHint(failed, "", other) != "" {
		t.Error("another failure is not a credentials failure")
	}
	if credentialHint(updexec.HostReport{Host: "macbox", Results: failed.Results}, "", noUser) != "" {
		t.Error("no capture, nothing to read: no hint")
	}
	if credentialHint(failed, "", nil) != "" {
		t.Error("no reader: no hint")
	}
}

// A credential error an earlier step shrugged off does not explain a later,
// different failure.
func TestCredentialHintReadsOnlyTheFailedStep(t *testing.T) {
	rep := updexec.HostReport{Host: "macbox", Output: "log", Results: []updexec.Result{
		{Step: "repo.sync", Status: updexec.OK},
		{Step: "repo.converge", Status: updexec.Failed},
	}}
	capture := captureOf(
		"=== step repo.sync (sync) ===",
		"warning: optional clone: could not read Username for 'https://github.com': terminal prompts disabled",
		"=== step repo.converge (run) ===",
		"make: *** [install] Error 2",
	)
	if h := credentialHint(rep, "", capture); h != "" {
		t.Errorf("the failed step had no credential error, got hint %q", h)
	}
	if stepSection("no banners here", "repo.sync") != "" {
		t.Error("a capture without the step's banner has no section")
	}
}
