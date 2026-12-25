package repo_test

import (
	"testing"

	"github.com/sfc-gh-eraigosa/dotfiles/sdk/gss/internal/repo"
)

func TestRemoteHost(t *testing.T) {
	at := "@"
	for url, want := range map[string]string{
		"https://GitHub.com/o/r.git\n":                "github.com",
		"https://x" + at + "ghe.example:8443/o/r":     "ghe.example",
		"ssh://git" + at + "ghe.example:2222/o/r.git": "ghe.example",
		"git" + at + "github.com:o/r.git":             "github.com",
		"work-alias:o/r.git":                          "work-alias",
		"/srv/o/r.git":                                "",
		"../r":                                        "",
		"file:///srv/o/r.git":                         "",
		"":                                            "",
	} {
		if got := repo.RemoteHost(url); got != want {
			t.Errorf("RemoteHost(%q) = %q, want %q", url, got, want)
		}
		if got, want := repo.OverSSH(url), want != "" && url[:4] != "http"; got != want {
			t.Errorf("OverSSH(%q) = %v", url, got)
		}
	}
}
