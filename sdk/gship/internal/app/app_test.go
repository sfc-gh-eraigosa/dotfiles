package app

import "testing"

func TestParsePR(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		repo string
		err  bool
	}{
		{"7", 7, "", false}, {"#12", 12, "", false},
		{"https://github.com/a/b/pull/2166", 2166, "a/b", false},
		{"https://github.com/a/b/pull/9/files", 9, "a/b", false},
		{"x", 0, "", true}, {"0", 0, "", true}, {"https://github.com/a/b/pull/x", 0, "", true},
	}
	for _, c := range cases {
		n, repo, err := ParsePR(c.in)
		if n != c.n || repo != c.repo || (err != nil) != c.err {
			t.Errorf("%s: %d %s %v", c.in, n, repo, err)
		}
	}
}
