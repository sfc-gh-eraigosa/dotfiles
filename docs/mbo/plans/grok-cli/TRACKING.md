# grok-cli — live state ledger

- **Plan:** [`../grok-cli.md`](../grok-cli.md) · **State:** planning (docs only; nothing built)

## 0. Worker registry
| Worker | Branch | Purpose | PR |
| :-- | :-- | :-- | :-- |
| `grok-cli/<user>/design` | `feature/grok-cli/<user>/design` | mbo artifacts | #489 |

## 1. Task ledger
| # | Task | Status | Commit | Evidence |
| :-- | :-- | :-- | :-- | :-- |
| 1 | Spike on a real host | todo | — | — |
| 2 | gff flags | todo | — | — |
| 3 | Installer | todo | — | — |
| 4 | Hook adapter | todo | — | — |
| 5 | Config provisioner | todo | — | — |
| 6 | Skills dest | todo | — | — |
| 7 | Plugins + MCP | todo | — | — |
| 8 | Aliases + doctor | todo | — | — |
| 9 | gsl | todo | — | — |
| 10 | Windows | todo | — | — |
| 11 | Wire install.sh | todo | — | — |
| 12 | Docs + allowlist | todo | — | — |
| 13 | Live matrix + closeout | todo | — | — |

## 2. Feature → proof matrix (spec §5)
| Feature | Proof | Status |
| :-- | :-- | :-- |
| F1 install / repair | `grok_install_test.sh` + live matrix | todo |
| F2 canonical binary / doctor | `grok_install_test.sh` doctor cases | todo |
| F3 config | `install_grok_skills_test.sh` | todo |
| F4 guards (once-only) | `grok_adapter_test.sh` | todo |
| F5 skills | `grok inspect` evidence | todo |
| F6 plugins/MCP | `sync-plugins_test.sh` | todo |
| F7 aliases | `aliases_test.sh` | todo |
| F8 gsl | Go tests + golden | todo |
| F9 flags | `install_test.sh`, gff lint | todo |
| F10 Windows | script test + Windows evidence | todo |
| F11 docs | `git status` visibility + link check | todo |

## 3. Validation done-when — the stop condition
- [ ] Spike facts recorded; plan amended where reality differed
- [ ] All §1 rows `done` with SHA + output
- [ ] Live evidence: Pi · Jetson · Spark · macOS · WSL · native Windows
- [ ] `make lint-shell lint-portability security skill-evals` + `gff lint` green
- [ ] `sdk/gsl` ≥60%, `-race` clean
- [ ] Every flag default on, skip + restore tested

## 4. Blockers & escalations
- Jetson Nano glibc vs the native binary: unverified (spec §7.8).
- `grok` not installed on the planning host; docs are silent on eight items (spec §7).

## 5. Session log (append-only)
- 2026-11-29 — Researched docs.x.ai; operator decisions: own `~/.grok/hooks` + compat off; WSL + native Windows; every part gff-flagged default on; add gsl, MCP, plugins, skills. Spec + plan + trio written.
