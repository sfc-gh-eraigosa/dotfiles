// Package version is the single source of truth for gship build metadata.
//
// The four vars are injected at link time by sdk/gship/build.sh via
// `-X github.com/sfc-gh-eraigosa/dotfiles/sdk/gship/internal/version.<Var>=<value>`.
// No other package declares build vars. In any binary built without those
// ldflags — `go test`, `go run`, a plain `go install` — the defaults below
// render (dev / none / unknown / false).
package version

import "fmt"

// Build-time metadata, overridden by the linker (see build.sh).
var (
	Version   = "dev"
	Commit    = "none"
	BuildDate = "unknown"
	Dirty     = "false"
)

// String renders the gss-style version block.
func String() string {
	return fmt.Sprintf("gship v%s\n  Commit:      %s\n  Dirty:       %s\n  Build Date:  %s\n  Description: gship — the deterministic engine behind /shipit: gates, reviews, merge rules, soak, run ledger",
		Version, Commit, Dirty, BuildDate)
}
