# AI Assistant Plugins & Extensions

This repository provides a **unified, declarative framework** for managing the capabilities of your AI assistants. By using a single source of truth, we ensure that **Claude Code**, **Antigravity CLI** (`agy`) and **Grok Build** (`grok`) have the tools they need to be effective while staying reproducible across different machines.

- **Manifest**: [`ai/plugins.yaml`](../ai/plugins.yaml)
- **Infrastructure Hub**: [`ai/AGENTS.md`](../ai/AGENTS.md)
- **Sync Engine**: [`opt/scripts/system/sync-plugins.sh`](../opt/scripts/system/sync-plugins.sh)

## 🔄 The Sync Workflow

The `install.sh` script automatically provisions the extensions listed in the manifest. You can also re-sync manually at any time using the `sync-plugins` command.

```bash
# Preview the sync (dry-run)
sync-plugins --dry-run

# Execute the sync for the active assistant
sync-plugins
```

The synchronization is **ensure-only**: it installs, enables, and **updates to latest** what is listed, but never removes existing extensions. A host can switch individual plugins and MCP servers off with gff flags (see [Slimming a host](#-slimming-a-host)); that disables, it never uninstalls.

## 🤖 Supported Assistants

### Claude Code
Plugins are installed from Anthropic's official marketplace (`claude-plugins-official`), plus any extra marketplaces listed in `plugins.yaml` (e.g. `karpathy-skills` ← `forrestchang/andrej-karpathy-skills`).
- **Manage**: `claude plugin list` / `install` / `enable`; `claude plugin marketplace add <owner/repo>`.

### Antigravity CLI
Plugins are git-source based, installed via `agy plugin install <source>`. Legacy Gemini CLI extension repositories (e.g., the `gemini-cli-extensions` organization) remain valid sources.
- **Manage**: `agy plugin list` / `install` / `enable`; `agy plugin import gemini|claude` imports a legacy setup.

### Grok Build (`grok`)
On by default, with Claude and Antigravity. `gff set install.ai.grok false` skips the grok section of `sync-plugins` (and `gff set install.tools.grok false` skips the binary). An exact `false` is the only skip.

Grok reads **Claude marketplaces** (`.claude-plugin/` indexes). A non-synced plugin Grok can install has a
`grok: { plugin: <id> }` block next to its `claude:` block, and that marketplace has a `grok:` source.
`karpathy-skills` does not: Grok reports that catalog has no installable plugins, and that failure makes
`grok plugin marketplace update` exit 1 for the catalogs that did update. Claude still installs it.
`sync-plugins` runs `grok plugin marketplace add`, then per row `install <id> --trust` (without `--trust`
grok stops at a trust prompt), `enable`, `update`. Account-synced rows (`<name>@synced`) are Claude-only.
- **Needs a signed-in grok.** Every `grok plugin ...` verb refuses to run signed out, so sync-plugins skips
  the install pass with a note until `grok login` (headless: `grok login --device-code`) and the next run installs.
- **Flags** are the same ones as for Claude: `ai.plugin.<name>=false` runs `grok plugin disable`; `ai.mcp.<server>=false`
  adds the server to `disabled_mcp_servers` in `~/.grok/config.toml` (works signed out; recorded in
  `grok-mcp-flags.json` so a flag turned back on removes only what sync-plugins added); `ai.grok.plugins=false` skips
  the whole grok section.
- **Manage**: `grok plugin list` / `install` / `enable` / `disable` / `update`; `grok mcp list|doctor|enable|disable`.
- Unverified until a signed-in run (plan task 13): that the `name@marketplace` id syntax is what `grok plugin install` takes.

---

## 🛠️ The Plugin Catalog

We maintain a mapping of equivalent capabilities. Grok installs the Claude plugin id for each row that has a `grok:` block. `karpathy-skills` has none: Grok reports that catalog has no installable plugins, so Claude keeps it and Grok does not.

| Feature / Tool | Claude Plugin | Antigravity Plugin Source |
| :--- | :--- | :--- |
| **Workflow Skills** | `superpowers` | `https://github.com/obra/superpowers` |
| **GitHub Integration** | `github` | `https://github.com/gemini-cli-extensions/conductor` |
| **Code Review** | `code-review` | `https://github.com/gemini-cli-extensions/code-review` |
| **Agent Creation** | `skill-creator` | `https://github.com/jduncan-rva/gemini-agent-creator` |
| **Local Memory** | `remember` | `https://github.com/Beledarian/mcp-local-memory` |
| **MCP Toolbox** | `mcp-apps` | `https://github.com/gemini-cli-extensions/mcp-toolbox` |
| **PR Toolkit** | `pr-review-toolkit` | (covered by code-review) |
| **Go LSP** | `gopls-lsp` | (native or via MCP) |
| **AWS Suite** | `aws-core`, `aws-serverless` | (GCP native equivalents available) |
| **Karpathy Guidelines** | `andrej-karpathy-skills` (marketplace `karpathy-skills`) | — (Claude-only) |

## 📖 Feature Highlights

### **superpowers — Workflow Intelligence**
Provides the core skills that drive *how* work gets done: brainstorming, writing/executing plans, TDD, systematic debugging, and requesting code reviews. 
- **Claude**: Automatically activates via the `Skill` tool.
- **Antigravity**: Automatically activates via `agy`'s skill mechanism.

### **code-review — Quality Assurance**
Focused correctness review of the current diff or a specific PR.
- **Try**: `/code-review` (Claude) or use the code-review agent (Antigravity).

---

## 🪶 Slimming a host

Every plugin row in `ai/plugins.yaml`, every server under a row's `mcp:`, and the claude.ai connectors each have a gff flag, **on by default** (area `ai` in `.github/gff/features.yaml`). Each running Claude Code session starts its own copy of every local MCP server (the `uvx` and `npx` ones), so on a small board like the Jetson they cost real memory. Turn off what the host does not use, then re-run the sync:

| Flag | false means | How |
| :-- | :-- | :-- |
| `ai.plugin.<name>` | the plugin is off on this host | `claude plugin disable <plugin>`; no install or update for it |
| `ai.mcp.<server>` | that one server is off; the rest of the plugin stays | an entry in `deniedMcpServers` in `~/.claude/settings.json`, matched on the server's command line or URL as the installed plugin declares it |
| `ai.connectors.claude-ai` | the claude.ai connectors (Gmail, Drive, Calendar, Slack, …) are off | `disableClaudeAiConnectors: true` in `~/.claude/settings.json` |

```bash
gff set ai.plugin.aws-core false      # every flag: gff list | grep '^ai\.'
gff set ai.mcp.pdf false
gff set ai.connectors.claude-ai false
sync-plugins --dry-run                # the plan: disables and denials
sync-plugins                          # apply; restart Claude Code sessions
```

Setting a flag back to true (or `gff unset`) and re-syncing undoes it: the plugin is enabled again, and only the settings entries sync-plugins wrote are removed (it records them in `~/.local/state/dotfiles/claude-mcp-flags.json`); entries and a connectors switch you set by hand stay. Plugins synced from the claude.ai account appear as `<name>@synced` rows with `synced: true`: they have flags too, but sync-plugins only enables or disables them. A server named in `mcp:` that the installed plugin no longer declares is reported with a warning and not denied.

## ➕ Adding a New Plugin

To add an extension to your environment, add a row to [`ai/plugins.yaml`](../ai/plugins.yaml):

```yaml
  - name: my-new-tool
    enabled: true
    claude: { plugin: my-tool@claude-plugins-official }
    antigravity: { source: https://github.com/owner/repo }
```

After editing, run `sync-plugins`. The sync engine handles the platform-specific installation commands (e.g., running `agy plugin install <source>` non-interactively with a timeout guard).
