package cmd

import (
	"strings"
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/fleet/internal/updexec"
)

// A host whose git had no GitHub credential over ssh gets one hint naming the
// two usual causes: it is this machine and fleet ran it over ssh, where the
// macOS keychain is locked (#506), or the host has no git credential helper.
func TestCredentialHintOnlyWhenGitHadNoCredentialsOverSSH(t *testing.T) {
	failed := updexec.HostReport{Host: "macbox", Output: "log", Results: []updexec.Result{{Step: "repo.sync", Status: updexec.Failed}}}
	ok := updexec.HostReport{Host: "macbox", Output: "log", Results: []updexec.Result{{Step: "repo.sync", Status: updexec.OK}}}
	noCreds := func(string) ([]byte, error) {
		return []byte("17:17:50 !! fatal: could not read Username for 'https://github.com': Device not configured\n"), nil
	}
	other := func(string) ([]byte, error) { return []byte("fatal: repository not found\n"), nil }

	h := credentialHint(failed, "", noCreds)
	for _, want := range []string{"macbox", "ssh -G macbox", "hostname", "LocalHostName", "keychain", "gh auth setup-git"} {
		if !strings.Contains(h, want) {
			t.Errorf("hint %q lacks %q", h, want)
		}
	}
	if credentialHint(failed, "local", noCreds) != "" {
		t.Error("a host run locally did not go through ssh: no hint")
	}
	if credentialHint(ok, "", noCreds) != "" {
		t.Error("a host that succeeded needs no hint")
	}
	if credentialHint(failed, "", other) != "" {
		t.Error("another failure is not a credentials failure")
	}
	if credentialHint(updexec.HostReport{Host: "macbox", Results: failed.Results}, "", noCreds) != "" {
		t.Error("no capture, nothing to read: no hint")
	}
	if credentialHint(failed, "", nil) != "" {
		t.Error("no reader: no hint")
	}
}
