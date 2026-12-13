# sdk/gship — agent guide

`gship` is the deterministic engine behind the `/shipit` skill
(`ai/skills/shipit/`): the skill keeps the judgment, gship does the mechanics.
It validates `.shipit.yaml`, conducts and records the native and second
reviews, runs the land gates with each command and its output as evidence,
merges only when every rule holds, records last known good, runs the soak,
writes failure records, and keeps the run ledger that sub-agents update.

User docs: [README.md](./README.md). How the skill maps onto it:
[docs/skill-map.md](./docs/skill-map.md).

## Layout

- `pkg/shipit` — the `.shipit.yaml` contract: types, the `solo`/`team`
  presets, load (defaults < preset < file < `rules:` overlay), validation
  (unknown keys reported; waivers refused). Public: other tools may read the
  same config.
- `internal/runner` — the only seam that runs programs (`Exec`, and `Fake` for
  tests). Every gh, git, ssh, model CLI and repo command goes through it.
- `internal/gh` — `gh` CLI wrapper (PR view, files, diff, required checks,
  review threads, user, permission); keeps each command as evidence.
- `internal/app` — the shared context: config, runner, gh, root, clock, env,
  and where a PR's evidence and `.gship/<pr>/` state live.
- `internal/review` — native and second review runs, diff splitting, verdict
  parsing, triage/skip/ingest, the reviews-gate rule.
- `internal/providers` — second-review provider choice (never the author's
  family).
- `internal/gates` — the gates in order, including the merge rules.
- `internal/merge` — `gship merge`: gates, then who is asking, then the merge.
- `internal/signal`, `internal/soak`, `internal/record` — readings, last known
  good, the soak, failure records and the proof.
- `internal/ledger` — `.gship/runs/<id>/` run ledger, status, cost, tuning.
- `internal/brief`, `internal/cfginit` — generated sub-agent briefs, the model
  table, `config init`.
- `cmd/` — one file per verb group; `NewRootCmd(factory)` builds a fresh tree
  (tests inject a factory with fakes). Exit codes live only in `main.go`:
  0 ok · 1 a gate or rule failed · 2 usage or refused · 3 a signal differs.

## Rules

- **Non-waivable, in code, not config:** the native review; the user's word
  for an agent-driven merge (`--by-user`); hooks; the gff gate; the five land
  gates and their order; `retry.max` at most 2. A config key that tries is
  refused (exit 2) and dropped, and the rule stays. Keep it that way.
- **No network in tests.** Everything external goes through `runner.Runner`;
  tests use `runner.Fake` (see `internal/testkit`). The e2e test
  (`cmd/e2e_test.go`) runs on a temp git repo.
- **Evidence is real output.** Gate lines carry the command and a short
  summary of what it printed; never a typed claim. README demos are pasted
  from real runs (`sed "s#$HOME#~#g; s#$USER#<u>#g"`).
- **No profile details in evidence.** `gh pr view` JSON is digested to the
  fields gship read; do not log raw author objects.
- State files are written atomically; the run ledger takes a per-run lock and
  appends to `events.jsonl`, so parallel sub-agents are safe.
- Go modules: no `replace`, no vendoring. `sdk/libs` is required by its
  published tag.
- The module root must stay `go run`-able: never move `main.go`.

## Test

```bash
cd sdk/gship && go vet ./... && go test ./... && gofmt -l .
go test ./internal/gates -update   # refresh the golden after an intended change
```
