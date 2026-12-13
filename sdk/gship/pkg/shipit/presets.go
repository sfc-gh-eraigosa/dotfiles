package shipit

// defaultsYAML is what a repo with no .shipit.yaml gets: the skill's defaults.
const defaultsYAML = `
profile: custom
workers:
  never_main: true
  start: gss feature start <name> --description "<description>"
  add: gss feature worker add --feature <name> --purpose <purpose> --description "<description>"
  save: gss feature checkpoint
  body: gss feature checkpoint --body-from <file>
  rebase: gss feature rebase
  restack: gss feature restack
  merged: gss feature merged
demo:
  required: true
review:
  native:
    mode: required
    command: /code-review high <PR>
    run: claude -p --model <model>
    family: anthropic
    after: pr-exists
    timeout: 45m
  second:
    mode: required
    parallel: 2
    providers:
      - {name: grok, family: xai, command: "grok -p", max_prompt_kb: 20, timeout: 45m}
      - {name: agy, family: google, command: "agy -p", max_prompt_kb: 20, timeout: 45m}
      - {name: local, family: alibaba, command: "ollama run qwen3:32b", max_prompt_kb: 12, timeout: 30m}
  human:
    required: 0
    self_approve: true
    codeowners: false
merge:
  command: gss feature pr --ready --merge
  method: squash
  via: command
  label: ready-for-merge
  who: author
  require: [checks]
ship:
  when: after-merge
retry:
  max: 2
soak:
  every: 10m
  total: 30m
gates: [reviews, ci, evidence, shipped, soak]
budget:
  warn: 80%
  stop: 100%
status:
  every: 10m
models:
  explore: {model: haiku, effort: low, max_agents: 4}
  write-unit: {model: sonnet, effort: medium, max_agents: 4}
  hard-code: {model: opus, effort: high, max_agents: 1}
  native-review: {model: opus, effort: high, max_agents: 1}
  second-review: {model: provider, effort: high, max_agents: 2}
  verify: {model: sonnet, effort: low, max_agents: 2}
  triage: {model: sonnet, effort: medium, max_agents: 1}
  status: {model: haiku, effort: low, max_agents: 1}
`

// presets are layered over the defaults by `profile:`; every key stays
// overridable by the file.
var presetsYAML = map[string]string{
	"custom": ``,
	// One person: native review always, second review when a provider
	// answers, no human approvals, the author queues the merge on the
	// user's word.
	"solo": `
review:
  second:
    mode: optional
    reason: "solo profile: a second review runs when a provider answers; the gate records a skip, never silently"
  human:
    required: 0
    self_approve: true
    codeowners: false
merge:
  who: author
  require: [checks, up_to_date]
`,
	// A team: native and second review, N human approvals, no self-approval,
	// CODEOWNERS honoured, unresolved threads block, any maintainer merges.
	"team": `
review:
  second:
    mode: required
  human:
    required: 1
    self_approve: false
    codeowners: true
merge:
  who: any-maintainer
  require: [checks, up_to_date, no_unresolved_threads, no_changes_requested, approvals]
`,
}

// Profiles lists the accepted profile names.
var Profiles = []string{"solo", "team", "custom"}

// Model aliases kept from the first shipit.example.yaml.
var modelAliases = map[string]string{
	"survey": "explore",
	"unit":   "write-unit",
	"hard":   "hard-code",
	"review": "native-review",
}

// Jobs is the model table's row order.
var Jobs = []string{"explore", "write-unit", "hard-code", "native-review", "second-review", "verify", "triage", "status"}
