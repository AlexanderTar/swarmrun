Swarm (swarmrun) is an open-source tool that plans and delivers software with a team of coding agents you supervise from your Mac or Linux desktop.

<p align="center">
  <img src="assets/social-preview.png" alt="Swarm: run your coding agents as a team" width="100%">
</p>

# Swarm

[![CI](https://github.com/AlexanderTar/swarmrun/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/AlexanderTar/swarmrun/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/AlexanderTar/swarmrun)](https://github.com/AlexanderTar/swarmrun/releases/latest)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Go](https://img.shields.io/github/go-mod/go-version/AlexanderTar/swarmrun)](go.mod)
[![Platform: macOS | Linux](https://img.shields.io/badge/platform-macOS%20%7C%20Linux-lightgrey)](#requirements)
[![Website](https://img.shields.io/badge/website-swarmrun.dev-7c5cff)](https://swarmrun.dev)

Swarm is a local tool with three parts:

- **A daemon** (`swarm`) that keeps a board of epics, stories, tasks, bugs, chores and spikes, spawns coding agents in detached tmux sessions, and relays messages and checkpoints between them.
- **A web board** at http://127.0.0.1:7777 with hierarchy, kanban and dependency-graph views.
- **A menu bar app** (Swarm.app, macOS only) showing running agents, requests that need you, usage per agent, and notifications. On Linux the board, the CLI and desktop notifications cover the same ground (see [Linux](#linux)).

Supported agents: Claude Code (default), Codex, Antigravity CLI (`agy`), Cursor CLI (`cursor-agent`), Muse and Grok Build (`grok`). Delivery roles are orchestrator, coder, reviewer, UI reviewer, designer, researcher, debugger and mechanical worker.

## Who it's for

Swarm is for developers who already use a coding agent such as Claude Code, Codex, Antigravity, Cursor, Muse or Grok Build and want to run several at once on real work, without giving up review. It suits you if you:

- work on a Mac (macOS 14 or later) or a Linux desktop with a systemd user session;
- want to approve a spec before a feature is built, and to decide how the finished work is merged;
- want commits and pull requests under your own name and signature, with no agent attribution;
- want the board, specs, plans and history to stay on your machine, in `~/.swarm`.

## How work flows

1. **Start a spike.** From New orchestrator (menu bar or board) or `swarm new`. Describe the request, pick a feature or a debug spike, and optionally suggest repositories. A chore, for maintenance work, is the third choice: it has no spec or plan to approve and goes straight to work.
2. **Research, design and approve.** The spike delegates research questions, uses a designer and UI reviewer for new screens, and asks you to approve each spec section. Approvals happen in the menu bar or on the board.
3. **Get an epic (or a bug).** The plan assigns a workflow to every task and batches related TDD units into packages. You see plan lint and batching warnings before approval. Materialization creates the approved tree, including its roles, verify commands and dependencies.
4. **Start delivery.** Press Start orchestrator on the epic. The orchestrator creates worktrees and calls `swarm_workflow start` for each Ready package. One coder executes its units in order; the daemon starts one package review after the units are committed. Story review and root integration follow, then you accept the result.
5. **Supervise.** Open any agent's terminal from the menu bar or board, pause one agent or everything, and read checkpoints instead of transcripts.

Specs and plans live in `~/.swarm/specs` and `~/.swarm/plans`, not in your repositories. Commits and PRs are made under your name and signature, with no agent attribution.

## Requirements

These are for macOS. Linux has its own list under [Linux](#linux).

- macOS 14 or later, logged in to the GUI session
- [Homebrew](https://brew.sh)
- Go 1.27+, tmux 3.6+, Node 22 + pnpm 10 (to build the board), Xcode 16+ command line tools (to build the menu bar app)
- [Ghostty](https://ghostty.org) 1.3+
- [Ollama](https://ollama.com) with `qwen3-embedding:0.6b` (knowledge base search)
- At least one agent CLI, signed in: `claude`, `codex`, `agy`, `cursor-agent`, `muse` or `grok`
- Nothing to install for [superpowers](https://github.com/obra/superpowers): `swarm install` installs the superpowers plugins for every agent it finds (Cursor must be signed in first)
- graphify 0.9.71 ([Graphify-Labs/graphify](https://github.com/Graphify-Labs/graphify)), installed by swarm install through uv
- Git commit signing enabled (`commit.gpgsign=true`) in repositories agents work in

```bash
brew install go tmux pnpm uv node
brew install --cask ghostty ollama
ollama pull qwen3-embedding:0.6b
```

## Install

```sh
curl -fsSL https://swarmrun.dev/install.sh | sh
```

This works on macOS and Linux. Install [Homebrew](https://brew.sh) first ([Homebrew on Linux](https://docs.brew.sh/Homebrew-on-Linux) there). On macOS, also install the Xcode command line tools (`xcode-select --install`). Linux also needs `git` and `make`; see [Linux](#linux). The script installs the other tools.

Or build it by hand on macOS:

```bash
git clone https://github.com/AlexanderTar/swarmrun.git
cd swarmrun
make install        # builds swarm into ~/.swarm/bin and Swarm.app into /Applications
swarm install       # launchd service, tmux config, agent MCP/hooks/skill, first-run checks
swarm doctor        # verify everything
open /Applications/Swarm.app
```

`swarm install` does the following:

- writes `~/Library/LaunchAgents/dev.swarm.daemon.plist` and starts the daemon on 127.0.0.1:7777
- writes `~/.swarm/tmux.conf` (agents run on a private tmux socket, `tmux -L swarm`)
- for each installed agent, installs the superpowers plugins it supports, and adds the `swarm` MCP server, the Swarm hooks (inactive outside Swarm sessions) and the Swarm role skills (`swarm`, `swarm-orchestrator`, `swarm-spike`, `swarm-workflows`, `swarm-batching` and worker/reviewer skills)
- installs graphify 0.9.71 with uv and gives every agent the graphify skill
- scans your home folder for git repositories (hidden folders, `~/Library`, `~/Music`, `~/Pictures`, `~/Movies`, and `~/Downloads` are skipped by default; change exclusions in Settings)
- removes hooks and config left by Swarm 1.x
- links `swarm` into `~/.local/bin`

The first time the menu bar app opens a terminal, macOS asks for permission to control Ghostty. Allow it. The app also asks to send notifications.

### Code signing and macOS permissions

Local builds are signed with `codesign`. If ad-hoc signing (`-`) is used, macOS binds TCC privacy permissions to the binary's cryptographic hash (`cdhash`), causing permission prompts to re-appear whenever `swarm` is recompiled.

To keep permissions trusted permanently across rebuilds and redeploys, create a persistent local self-signed code-signing certificate named `Swarm Dev`:

```bash
# 1. Create a certificate configuration
cat << 'EOF' > /tmp/swarm-cert.conf
[ req ]
default_bits        = 2048
distinguished_name  = req_dn
prompt              = no
x509_extensions     = v3_code_sign

[ req_dn ]
CN = Swarm Dev

[ v3_code_sign ]
keyUsage = critical, digitalSignature
extendedKeyUsage = critical, codeSigning
basicConstraints = critical, CA:FALSE
EOF

# 2. Generate private key and certificate
openssl req -new -x509 -days 3650 -config /tmp/swarm-cert.conf -nodes -keyout /tmp/swarm-key.pem -out /tmp/swarm-cert.pem
openssl pkcs12 -export -legacy -inkey /tmp/swarm-key.pem -in /tmp/swarm-cert.pem -out /tmp/swarm-cert.p12 -passout pass:swarmdev -name "Swarm Dev"

# 3. Import and trust in your login keychain
security import /tmp/swarm-cert.p12 -k ~/Library/Keychains/login.keychain-db -P swarmdev -T /usr/bin/codesign
security add-trusted-cert -p codeSign -k ~/Library/Keychains/login.keychain-db /tmp/swarm-cert.pem
rm -f /tmp/swarm-cert.conf /tmp/swarm-key.pem /tmp/swarm-cert.pem /tmp/swarm-cert.p12
```

The `Makefile` automatically detects `Swarm Dev` when present in your keychain and uses it to sign `bin/swarm`. You can also override the identity via `SWARM_SIGN_IDENTITY="<Your Certificate Name>"`.

### Keychain access (per-agent usage numbers)

To show 5h/weekly usage in the menu bar, the daemon reads most agents' own login token via `security find-generic-password`, the same way any local CLI would. Not every agent touches the keychain, and Muse deliberately doesn't:

| Agent | Keychain item | Prompts? |
|---|---|---|
| Claude | `Claude Code-credentials` (account: your macOS username) | No |
| Cursor | `cursor-access-token` (account: `cursor-user`) | No |
| Codex | — reads its own CLI locally, no keychain | — |
| agy | — reads `~/.gemini/antigravity-cli/antigravity-oauth-token` directly, no keychain | — |
| Muse | — no keychain at all, see below | — |
| Grok | — no keychain: reads the weekly SuperGrok limit from grok's CLI billing API with the token grok caches in `auth.json` (no grok process; a rejected token is renewed by running `grok models`); per-session tokens and cost come from `grok usage`, and an exhausted quota seen in a session shows as a full meter | — |

Claude's and Cursor's items are created with the default `apple-tool:` keychain partition, so `security` (partition `apple-tool:`) can read them silently — clicking Allow once elsewhere is enough.

Muse's own login item (`ai.meta.dev.credentials`) is different: `muse login` locks it to Muse's own code-signing team (`partition_id: teamid:V9WTTPBFK9`), which excludes `security` regardless of how many times you click **Always Allow** — that dialog only grants the app-list ACL, a separate check that isn't the one blocking. Worse, `security set-generic-password-partition-list` to widen it is **not durable**: every time Muse's own client refreshes its token, it rewrites the item and resets the partition list back to team-only, silently undoing the widen and bringing the prompt back on Muse's own refresh cadence. So swarm doesn't touch this item at all — Muse usage is read by spawning a short-lived `muse serve` session and asking its MSP `usage/read` method directly (`internal/usage/muse.go`), which costs one cheap, zero-effort model turn on the normal poll cadence instead. No keychain access, no prompts, ever.

### Linux

Swarm runs on Linux with a systemd user session. It is tested on Pop!_OS 24.04 (COSMIC, systemd 255) and in CI on Ubuntu; other systemd desktop distributions should behave the same. The daemon, the board, the CLI and every agent work as on macOS; the menu bar app does not exist there.

Requirements:

- systemd (the daemon is a systemd user service) and a graphical session for the terminal button and desktop notifications
- Go 1.27+, Node 22 + pnpm 10 (to build the board)
- tmux 3.6 or later. Most distribution packages are older; [Homebrew on Linux](https://docs.brew.sh/Homebrew-on-Linux) has a current one (`brew install tmux`), or build it from source
- a terminal emulator for the board's terminal button: Ghostty, or whatever `xdg-terminal-exec` or `x-terminal-emulator` points to, or GNOME Terminal, Konsole, kitty, Alacritty, WezTerm, foot or xterm
- `notify-send` (libnotify) for desktop notifications, and `wl-copy` (Wayland) or `xclip`/`xsel` (X11) for copying out of agent panes
- optional: Ollama with `qwen3-embedding:0.6b` (knowledge base search), `uv` (graphify; `curl -LsSf https://astral.sh/uv/install.sh | sh`), `avahi-daemon` and `avahi-utils` (to reach the board as swarm.local over LAN)
- at least one agent CLI, signed in, and commit signing enabled, as on macOS

Install:

```sh
curl -fsSL https://swarmrun.dev/install.sh | sh
```

The installer needs a systemd user session, `git`, `make` and [Homebrew on Linux](https://docs.brew.sh/Homebrew-on-Linux). It installs Go, tmux, pnpm, uv, Node and Ollama from Homebrew, pulls the embedding model, builds Swarm and runs `swarm install`. `swarm install` keeps Homebrew ahead of `/usr/bin` on the daemon's `PATH`, so the daemon uses Homebrew's tmux rather than an older distribution one. It does not install a terminal emulator, `notify-send` or the clipboard tools. It starts Ollama only for the model download; `brew services start ollama` keeps it running after a restart.

Or build it by hand:

```bash
git clone https://github.com/AlexanderTar/swarmrun.git
cd swarmrun
make install        # builds swarm into ~/.swarm/bin (no menu bar app on Linux)
~/.swarm/bin/swarm install   # systemd user service, tmux config, agent MCP/hooks/skills; links swarm into ~/.local/bin
swarm doctor
xdg-open http://127.0.0.1:7777
```

On Linux `swarm install` writes `~/.config/systemd/user/dev.swarm.daemon.service` (or under `$XDG_CONFIG_HOME`), then runs `systemctl --user daemon-reload`, `enable` and `restart`. The unit restarts the daemon if it crashes and leaves the agents' tmux server running when the daemon restarts or stops (`KillMode=process`), as launchd does on macOS. Without linger, systemd stops user services when you log out; `swarm install` tells you when that is the case, and `loginctl enable-linger` keeps the daemon and your agents running. `swarm uninstall` disables and removes the unit.

What differs from macOS:

- **No menu bar.** Change settings with `swarm settings` and `swarm settings set KEY VALUE` (for example `swarm settings set max_concurrent_agents 6`, or `swarm settings set enabled_agents '["claude","codex"]'`). For `roles` and `notifications`, name only the entries to change: the others stay as they are, and `null` puts an entry back to its default. List notifications with `swarm notifications` (`--unread`, `--read-all`). Usage is `swarm usage`.
- **Notifications** show as desktop notifications (`notify-send`), following the same per-level center and sound settings. Only the installed daemon shows them.
- **Terminal button** on the board opens the agent's tmux session in your terminal emulator on the current desktop session. Over SSH or with no desktop, use `swarm attach NAME`.
- **Usage numbers**: Claude's come from `~/.claude/.credentials.json` instead of the keychain. Cursor's are not available yet on Linux.
- **LAN access** (`swarm auth set`, then `swarm lan enable`) publishes swarm.local through Avahi, which needs `avahi-daemon` running and `avahi-utils` installed; without them the board is still at the address `swarm lan status` prints. If a firewall such as ufw is on, allow the port.
- `swarm migrate` is for Swarm 1.x, which only ran on macOS; on Linux it has nothing to do.

### Upgrading from Swarm 1.x

```bash
swarm migrate --dry-run   # shows what will be imported and archived
swarm migrate
```

The old database is kept as `~/.swarm/swarm-v1.db`. The knowledge base is re-embedded in the background (`swarm kb status`).

## Updating

The installed daemon fetches your source checkout (the one `make install` ran in, recorded in `~/.swarm/state/source.json`; `~/.swarm/src/swarmrun` when none is recorded) once an hour. When `origin/main` is ahead of the installed build (`make install` records the commit it installed, so a pull whose build failed stays on offer) and the checkout is on `main`, clean and able to fast-forward, Swarm opens one **Swarm update** request in Needs you and sends one notification per new commit. A dirty, diverged or off-main checkout, or an unreachable origin, shows as a warning in `swarm doctor` instead and withdraws an open request. A commit you sent back is not asked about again until `origin/main` moves on; `swarm doctor` shows it as sent back.

Approving the request starts a helper that outlives the daemon restart (a `launchctl submit` job on macOS, a `systemd-run --user` unit on Linux). It first re-checks the checkout (still on `main`, no commits of its own, clean; otherwise the run stops at the pull step), then fetches and fast-forwards to the commit you approved, even when `origin/main` has moved on since (if the checkout was already pulled past it by hand, it builds that newer commit and records which one), and runs `make build app`, `make install`, `swarm install --yes --no-plugins` and `swarm restart`, stops at the first failure and writes each step to `~/.swarm/state/self-update-run.json`. The build comes before any install, so a failed pull or build leaves the installed daemon and Swarm.app untouched. `make install-app` swaps the app atomically (copy, move the old one aside, move the new one in) and restores the old app if a step fails. It leaves the plugins to the hourly plugin updater, so approving never updates plugins under running agents. The daemon is down for a few seconds during the restart; agents keep running in tmux.

`swarm doctor` has a **Swarm updates** row: up to date, update ready (commit and subject), a warning, or the last failure. A failed update also sends a notification.

`swarm update --check-env` lists the tools (`git`, `make`, `go`, `pnpm`, `node`, and on a Mac `swift` and `codesign`) the helper finds on the PATH recorded at install, and whether the `Swarm Dev` signing identity is available. Without that identity `make build` signs ad hoc and launchd refuses the new daemon, so run it once after installing.

## Menu bar app

- The menu bar shows active agents and each enabled agent's 5-hour usage (Cursor shows monthly usage, marked M).
- **Needs you**: answer questions and open approvals.
- **Agents**: orchestrators with their sub-agents; open a terminal or pause any row, or Pause all.
- **Usage**: pick an agent to see all its limits (for example Claude 5h, weekly, and per-model weekly).
- **Notifications**: everything that happened; Read all clears them.
- **Settings**: enabled agents, default agent/model/effort per role (model and effort lists come from each agent and refresh daily), the advisor model, notification categories, the limit on agents running at once (orchestrators included, 4 by default), repository discovery.

## Board

Open http://127.0.0.1:7777 (or Open board in the menu bar).

- **Hierarchy**: epics, bugs, chores and spikes with their children.
- **Kanban**: tasks (or stories, or top-level items) by status, in swimlanes per top-level item. Drag to change status; Swarm refuses moves that break the rules and says why.
- **Dependencies**: the dependency graph for an item's tree or its neighbourhood.
- **Needs you**: the same requests as the menu bar, with full spec sections for review.
- **Start orchestrator**: on any open epic, bug, chore or spike, with agent/model defaults you can override.

## CLI

```text
swarm install [--plugins] [--no-plugins] [--yes] [--dry-run] [--live]  set up the daemon service (launchd on macOS, systemd on Linux), tmux, superpowers plugins and agent integrations (--plugins: only install/update plugins) (--no-plugins: leave the plugins as they are; the self-update uses it) (--yes: remove the Swarm 1.x release folders without asking) (--dry-run: print the service file and the commands it would run, and stop; --plugins ignores it) (--live: act on the live service and agent configuration even with a non-default --home; see docs/isolated-runs.md)
swarm doctor [--legacy]            check prerequisites, agents, auth, superpowers, skills, Ollama, signing (--legacy: report Swarm 1.x state still on this Mac)
swarm status                       daemon, items, repositories, knowledge base
swarm new --name N --intent feature|debug|chore [--repo PATH...] [--agent A --model M --effort E] [--request TEXT]
swarm start KEY [--agent A --model M --effort E] [--repo PATH...]
swarm agents [--all]               list agents as a tree
swarm attach NAME                  attach to an agent's tmux session here
swarm pause NAME|--all [--group]   pause an agent, its group, or everything
swarm resume NAME|--all            resume an agent, or every paused one
swarm cancel NAME
swarm retry NAME [--note TEXT]     new attempt for a failed, crashed or interrupted agent
swarm ack NAME                     move a failed, crashed or interrupted agent to history
swarm requests                     list open requests
swarm answer REQ TEXT
swarm approve REQ
swarm confirm-repos REQ PATH... [--comment TEXT]
swarm request-changes REQ COMMENT
swarm items [--type T] [--status S] [-q TEXT]
swarm kb search QUERY | kb status
swarm mcp list | add NAME --url U | add NAME -- CMD... | add-json NAME JSON|- | remove|enable|disable NAME   the MCP servers every new agent loads
swarm repos [--rescan] | repos add PATH
swarm usage [--refresh]
swarm settings | settings set KEY VALUE   print the settings, or change one (VALUE is JSON, or plain text for a text setting)
swarm notifications [--unread] [--read-all]   list notifications, or mark them all read
swarm migrate [--dry-run | --resume | --rollback] [--live]
swarm uninstall                    remove the daemon service and agent integrations (keeps data)
```

## Advisor

Orchestrators can consult a stronger model before big decisions, when stuck, and before finishing. Other agents have no advisor. A Claude orchestrator with a Claude advisor uses Claude Code's built-in advisor (set with the Advisor default, e.g. Fable). Other orchestrators call `swarm_advise`; Swarm runs the advisor model you chose on a condensed copy of the agent's session and returns the answer. Muse can be the advisor too: it runs with writes, shell, web tools and MCP servers switched off, proven by a live write test. Advice shows up in each item's Checkpoints tab.

## How agents talk to Swarm

Each agent runs `swarm mcp` as an MCP server. Tools: `swarm_sync`, `swarm_checkpoint`, `swarm_ask`, `swarm_send`, `swarm_read`, `swarm_kb`, `swarm_report_bug` (records a bug in Swarm itself in the local store, with your transcript attached; list them with `swarm bugs`, file one on GitHub with `swarm bugs --issue ID`, `board: true` also files a Draft bug), `swarm_advise` (agents without Claude's built-in advisor), and for orchestrators `swarm_items`, `swarm_artifact`, `swarm_worktree`, `swarm_spawn`, `swarm_control`, `swarm_materialize`, `swarm_role_overrides`, `swarm_catalog`. Messages are stored in SQLite first; hooks and short notices only tell the agent to fetch them. Nothing an agent sends counts as your approval.

## Files

| Path | What |
|---|---|
| `~/.swarm/swarm.db` | board, agents, sessions, checkpoints, messages |
| `~/.swarm/kb/` | knowledge base (markdown) |
| `~/.swarm/run/daemon.token` | API token for the board and menu bar |
| `~/.swarm/logs/` | daemon logs |
| `~/.swarm/tmux.conf` | tmux config for agent sessions |
| `~/.swarm/specs`, `~/.swarm/plans` | specs and plans written by spikes |

## FAQ

**Which coding agents does Swarm work with?** Claude Code (the default), Codex, Antigravity CLI, Cursor CLI, Muse and Grok Build. Install at least one and sign in, then pick a different agent for each role if you like.

**Which systems does Swarm run on?** macOS 14 or later, and Linux with a systemd user session. The menu bar app is macOS only. On Linux the board, the CLI and desktop notifications cover the same ground.

**Where does Swarm keep its data?** In `~/.swarm` on your machine: the board and agent history in `swarm.db`, a markdown knowledge base and logs. The specs and plans that spikes write are in `~/.swarm/specs` and `~/.swarm/plans`, not in your repositories.

**Whose name goes on the commits?** Yours. Commits and pull requests are made under your name and signature, with no agent attribution. Swarm needs commit signing enabled in the repositories agents work in.

**Is Swarm free and open source?** Yes, under the Apache License 2.0.

**How do I install it?** Run `curl -fsSL https://swarmrun.dev/install.sh | sh` on macOS or Linux, then `swarm doctor`. See [Install](#install).

**Do I approve the plan before any code is written?** Yes, for a feature or a bug fix. You approve the spec one section at a time, or the debug report, in the menu bar or in the Needs you view on the board, and nothing is built before that. A chore starts without one.

**Which repositories can the agents change?** The repositories you suggest are a starting point, not a limit: the orchestrator can work in any local git repository the job needs. Agents write code in separate git worktrees, not in your checkout.

More answers are on the [FAQ page](https://swarmrun.dev/faq.html).

## Troubleshooting

- **Agent shows "Not signed in"**: run the agent once in a terminal and sign in (`claude`, `codex login`, `agy`, `cursor-agent login`, `muse login`, `grok login`), then Check again in Settings.
- **Grok shows "Not signed in" after `grok login`**: Swarm's grok home links `auth.json` and `auth.json.lock` to `~/.grok/`; rerun `swarm install` to restore the links, and `swarm doctor` to check them. Never start grok with `--debug-file` for a Swarm session: the file holds MCP bearer tokens and your account email in clear text.
- **Hooks fail with `node: command not found`**: the daemon's PATH comes from the launchd plist; rerun `swarm install` after installing Node.
- **Terminal button does nothing**: allow Swarm to control Ghostty in System Settings → Privacy & Security → Automation.
- **Usage shows `--` or a dimmed value**: the source was unreachable or the agent's login expired; open the agent once to refresh its login.
- **Search unavailable**: `ollama pull qwen3-embedding:0.6b`.
- **Doctor reports graphify as missing or too old**: run `swarm install` (install `uv` first with `brew install uv` if it is missing).
- **Commit signing fails in an agent session**: make sure gpg-agent has your key unlocked (sign one commit in any terminal), then resume the agent.
- **See agent sessions directly**: `tmux -L swarm ls`.
- **Linux: the terminal button says there is no desktop session**: the daemon opens windows on the session systemd knows about (`systemctl --user show-environment`). Log in to the desktop, or use `swarm attach NAME`.
- **Linux: hooks fail with `node: command not found`**: the daemon's PATH comes from the systemd unit; rerun `swarm install` from a shell where `node` is on PATH.
- **Linux: no desktop notifications**: install `notify-send` (libnotify-bin on Debian and Ubuntu). The daemon logs why it skipped one in `~/.swarm/logs/daemon.err.log`.
- **Linux: daemon status**: `systemctl --user status dev.swarm.daemon.service`.

## Development

```bash
make test      # go test ./... + web tests + swift test (the Swift tests only on macOS)
make e2e       # end-to-end run with the fake agent (no model calls)
make dev       # daemon on :17777 with a scratch ~/.swarm-dev
```

## Contributing

Bug reports and pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) for setup, the test and coverage gate, commit style, and how to let your own Swarm agents file the Swarm bugs they hit as issues or pull requests here. Everyone taking part follows the [Code of Conduct](CODE_OF_CONDUCT.md).

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

Third-party material keeps its own licence: the vendored skills under `internal/install/skills/vendor/` (see `internal/install/skills/vendor/README.md` and each skill's `VENDORED.md`) and the menu bar icons (`assets/icons/LICENSES.md`).
