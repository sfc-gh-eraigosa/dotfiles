# gsl — Go Status Line (`sdk/gsl`)

`gsl` renders a powerline-style status bar for Claude Code, Antigravity CLI and Grok Build.

- **Host detection** (`cmd/statusline.go` `deriveToolCtx`): `GSL_TOOL=grok` (set by the grok shim,
  `ai/grok/statusline-command.sh` -> `~/.grok/statusline.sh`) is authoritative because grok's payload
  has no self-identifying key; agy is detected by its in-band `product` key; everything else
  populated is Claude. Grok gets no Claude usage link and never reads `~/.claude/settings.json`.
  The grok fixture (`internal/payload/testdata/grok_doc.json`) is built from grok's documented
  payload, **not a live capture** — replace it with a byte capture from a signed-in host.
  Known gap: the `mcp` segment still reflects `claude mcp list`.

- **Module path:** `github.com/sfc-gh-eraigosa/dotfiles/sdk/gsl`
- **Binary:** `gsl` (installed to `~/opt/bin/gsl` by `install.sh`)
- **External install:** `go install github.com/sfc-gh-eraigosa/dotfiles/sdk/gsl@<tag>` (tags: `sdk/gsl/vX.Y.Z`)
- **Build:** `bash sdk/gsl/build.sh` (injects version via `-ldflags -X .../sdk/gsl/internal/version.*`)
- **Skill:** [`skill/SKILL.md`](./skill/SKILL.md) drives the `gsl-status` agent skill.
- **Font helpers:** `scripts/` holds the Nerd Font installers wired into `install.sh`.
- **MCP:** `internal/mcp` — `Get` reads a per-cwd cache and **never spawns** (it is on the
  render path); `Refresh` is the only probe, run detached by `gsl mcp refresh`. Fixtures are
  byte captures of real `claude mcp list` (`internal/mcp/testdata/README.md`) — never retype them.
- **Colour:** `internal/style` (`ResolveBlockColors`, `ParseColor`, `DetectColorMode`) is the
  one colour engine; segments emit **no escapes** (roles travel as `LinkSpan.Role`), the
  render join layer paints. Palettes come from `sdk/libs/tui/theme`.
- **Studio:** `internal/tui` — bare `gsl config`, value-semantic, built on `sdk/libs/tui`
  (read its GUIDE first). Its README key table renders from `tui.Keys()` (pinned by a test).
- **Tests:** the `cmd` suite is hermetic (TestMain stubs git/gh/MCP/video); CI runs `-race`,
  `go vet` and `GSL_STRICT_CHECK=1 scripts/check-deps.sh` (`.github/workflows/docker-image.yml`).

See [docs/](./docs/) for design notes and the [README](./README.md) for usage.
