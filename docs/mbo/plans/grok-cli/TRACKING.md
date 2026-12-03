# grok-cli — live state ledger

- **Plan:** [`../grok-cli.md`](../grok-cli.md) · **State:** planning (docs only; nothing built)

## 0. Worker registry
| Worker | Branch | Purpose | PR |
| :-- | :-- | :-- | :-- |
| `grok-cli/<user>/design` | `feature/grok-cli/<user>/design` | mbo artifacts | #489 |

## 1. Task ledger
`done` = committed with observed output in `evidence/`. `partial` / `unverified` say what is missing.

| # | Task | Status | Commit | Evidence |
| :-- | :-- | :-- | :-- | :-- |
| 1 | Spike on a real host | **partial** — items 1-7 recorded from grok 1.0.92 + the guide it ships; signed-in facts (plugin id syntax, `search_replace` keys, real payload captures) and item 8 (Jetson glibc) remain | d3da376 | `evidence/spike/FINDINGS.md` |
| 2 | gff flags | done (later reshaped by 91619b9 + f9e6361) | 4d4f976 | `evidence/flags/lint.txt` |
| 3 | Installer | done (Pi aarch64 run live; others stubbed) | 7f7258a | `evidence/installer/test.txt` |
| 4 | Hook adapter | done | fea5e9b, 4fbddeb | `evidence/adapter/test.txt` |
| 5 | Config provisioner | done | 57e6acb, a8053d9 | `evidence/config/` |
| 6 | Skills dest | done | 7480ce1 | `evidence/skills/sync-skills.txt` |
| 7 | Plugins + MCP | done (signed-in install path stub-tested only) | d60fe9e | `evidence/plugins/sync-plugins.txt` |
| 8 | Aliases + doctor | done | 6785f84 | `evidence/aliases/aliases.txt` |
| 9 | gsl | done (fixture is doc-derived; `-race` not runnable on this host) | bbdb52f | `evidence/gsl/` |
| 10 | Windows | **unverified** — script written, structure-tested, **never executed** | f9e6361 | `evidence/windows/structure.txt` |
| 11 | Wire install.sh | done | 91619b9 | `evidence/wiring/install-and-sanity.txt` (whole `make shell-test`: 87 passed, 0 failed) |
| 12 | Docs + allowlist | done | 91619b9 | all new files visible to `git status` |
| 13 | Live matrix + closeout | **todo** — needs a signed-in grok and hosts: Jetson, Spark, macOS, WSL, Windows | — | — |

## 2. Feature → proof matrix (spec §5)
| Feature | Proof | Status |
| :-- | :-- | :-- |
| F1 install / repair | `grok_install_test.sh` (29) + live Pi run | done on Pi; other hosts todo |
| F2 canonical binary / doctor | `ai/grok/aliases_test.sh` (21) | done |
| F3 config | `install_grok_skills_test.sh` (49), `apply-forced-toml_test.sh` (24) | done |
| F4 guards (once-only) | `grok_adapter_test.sh` (27) + sanity-check live probe (12) | done; real-payload keys todo |
| F5 skills | `sync-skills_test.sh` (13); `grok inspect` needs sign-in | links done; inspect todo |
| F6 plugins/MCP | `sync-plugins_test.sh` (87) | done with stub grok; live todo |
| F7 aliases | `ai/grok/aliases_test.sh` (21; bash + zsh) | done |
| F8 gsl | Go tests, doc-derived fixture | done; live capture todo |
| F9 flags | `install_test.sh` (54), `gff lint` | done |
| F10 Windows | structure test (25) | **unverified** — never executed |
| F11 docs | `git status` visibility | done |

## 3. Validation done-when — the stop condition
- [ ] Spike facts recorded; plan amended where reality differed
- [ ] All §1 rows `done` with SHA + output
- [ ] Live evidence: Pi · Jetson · Spark · macOS · WSL · native Windows
- [ ] `make lint-shell lint-portability security skill-evals` + `gff lint` green
- [ ] `sdk/gsl` ≥60%, `-race` clean
- [x] Install-level flags default ON as of 2026-12-03 (fail-open `gff_on`; an exact false still skips). They were default OFF from 2026-11-30 through 2026-12-02 (see spec §10). `ai.grok.*` sub-flags stay default on inside them

## 4. Blockers & escalations
- **Needs the user:** `grok login --device-code` on this Pi — unlocks `grok plugin`, `grok inspect`, `grok mcp` and real hook / status-line payload captures (Task 13).
- Jetson glibc vs the native binary, Spark, macOS, WSL and native Windows are not reachable from this host: unverified (spec §7.8).
- `go test -race` cannot run on the Pi 5 (ThreadSanitizer VMA range); CI covers it.
- `make lint-markdown` needs `markdownlint-cli2`, absent here.

## 5. Session log (append-only)
- 2026-11-29 — Researched docs.x.ai; operator decisions: own `~/.grok/hooks` + compat off; WSL + native Windows; every part gff-flagged default on; add gsl, MCP, plugins, skills. Spec + plan + trio written.
- 2026-11-30 — Build: Tasks 1-12 committed on `feature/grok-cli/<user>/build` (stacked on design PR #489). Reshaped flags per docker/AGENTS.md (binary deps / config split) and the WSLENV namespace. Caught and fixed along the way: xAI's installer edits symlinked rc files (run with SHELL=/bin/false); a fragment-comment leak in the TOML merge; two hardcoded-rc evidence lines (regenerated from real exit codes). Whole `make shell-test`: 87 passed, 0 failed.
