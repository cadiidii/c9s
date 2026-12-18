# c9s

[![CI](https://github.com/cadiidii/c9s/actions/workflows/ci.yml/badge.svg)](https://github.com/cadiidii/c9s/actions/workflows/ci.yml)

A [K9s](https://k9scli.io/)-inspired terminal UI for browsing, searching and
resuming your AI coding-agent sessions. It reads the session history that
[Claude Code](https://claude.com/claude-code), [pi](https://pi.dev) and
[OpenAI Codex CLI](https://github.com/openai/codex) already keep on disk, so
"which session did I build that in?" is one keystroke away, whichever agent ran it.

Switch contexts, drill from project → session → per-query cost breakdown,
filter by name, run a full-text search across every transcript, then resume a
session, view its raw transcript, or delete it — all keyboard-driven.

> **Note:** c9s reads undocumented, internal session formats of those tools,
> which can change between versions. Parsing is tolerant (bad lines are
> skipped) but a tool update may need a c9s update. Only the local session
> files are read; nothing is sent anywhere. c9s is not affiliated with
> Anthropic, OpenAI or pi.

## Features

- **One view over several agents** — Claude Code, pi and Codex sessions side by
  side in a merged `all` context, grouped by project directory, with a HARNESS
  column; resume or start a session in the agent that owns it.
- **Search like k9s** — `/` filters live by name, id, prompt, project, branch or
  agent (`harness:pi`); `:grep <text>` searches the full text of every
  transcript (~0.4 s over 400 MB of history).
- **Fast** — files parse in parallel and summaries are cached, so warm starts take
  milliseconds.
- **Multi-profile contexts** — switch between isolated `CLAUDE_CONFIG_DIR`
  profiles without leaving the TUI.
- **Real usage data** — project and session lists are built by scanning your
  actual `~/.claude*/projects/*.jsonl` transcripts, not mock data.
- **Cost tracking with no hardcoded price table** — session cost/tokens come
  directly from Claude Code's own `cost-state` records, so figures never go
  stale when Anthropic's pricing changes.
- **Per-query cost breakdown** — drill into a session to see an estimated
  cost per individual prompt, derived from the session's own authoritative
  total (no separate pricing table to maintain).
- **Full-screen, k9s-style layout** — fills the terminal, resizes live and
  scrolls long lists; the Session View shows each session's name and its
  last prompt.
- **Session names from Claude Code** — the NAME column shows the name you set
  with `/rename` in Claude Code, falling back to the title Claude Code generated;
  a name set in c9s with `R` overrides both.
- **Session actions** — new (`n`), resume (`r`), view raw log in `$EDITOR` (`v`), delete
  with confirmation (`d`).

## Installation

Requires Go 1.24+. Pre-built macOS/Linux binaries are on the
[releases page](https://github.com/cadiidii/c9s/releases).

```sh
go install github.com/cadiidii/c9s@latest
```

Or from source:

```sh
git clone <this-repo> ~/c9s
cd ~/c9s
go build -o c9s .
```

To run `c9s` from anywhere, put the binary on your `PATH`, e.g.:

```sh
mkdir -p ~/bin
cp ~/c9s/c9s ~/bin/c9s
echo 'export PATH="$HOME/bin:$PATH"' >> ~/.zshrc   # if not already on PATH
source ~/.zshrc
```

## Configuration

c9s reads `~/.config/c9s/config.yaml`. If it doesn't exist, it falls back to
two built-in defaults (`work` → `claude-work`, `personal` → `claude-personal`).

```yaml
current-context: work
contexts:
  work:
    alias: "claude-work"
    base_dir: "~/.claude-work"
    env:
      ANTHROPIC_API_KEY: "env:WORK_API_KEY"   # resolved from your shell env
  personal:
    alias: "claude-personal"
    base_dir: "~/.claude-personal"
  pi:
    harness: pi                        # default is "claude"
    dir: "~/.pi/agent/sessions"        # optional; also honours PI_CODING_AGENT_SESSION_DIR
  codex:
    harness: codex
    dir: "~/.codex"                    # optional; also honours CODEX_HOME
```

Supported harnesses: `claude` (Claude Code), `pi` and `codex`. Codex records
tokens but no cost, so its cost shows as `—` (and projects mixing known and
unknown cost show `≥$x`); deleting a Codex session removes only its rollout
file, and the confirmation says Codex may still list it. Codex names come from
`session_index.jsonl`, then (read-only, if the `sqlite3` CLI is installed) the
thread database's name, then its generated title; its git branch comes from the
database too. When contexts span more
than one harness, c9s adds a virtual **`all`** context that merges every
context (projects are grouped by working directory) and shows a HARNESS
column. Resume (`r`) and new (`n`) launch the session's own agent. With no
config file, c9s adds `pi` / `codex` contexts automatically if
`~/.pi/agent/sessions` / `~/.codex/sessions` exist and opens on `all`.

Parsed session summaries are cached in `~/.cache/c9s/index.json` (validated by
file size and mtime, safe to delete) and files are parsed in parallel; on this
author's ~400 MB of history a cold scan of all harnesses takes ~1 s and a warm
one ~1 ms.

## Usage

```sh
c9s
```

c9s opens on the all-sessions list, so the session you were last working in is
at the top. Press `s` to switch to the per-project list and back.

### Command bar

| Command | Action |
|---|---|
| `:ctx`  | Switch to the Context View |
| `:proj` | Switch to the Project View |
| `:sess` | All-sessions view across every project, most recently used first (same as `s` from the Project View) |
| `:grep <text>` | Full-text search through every transcript in the current context (all harnesses in `all`); lists matching sessions with a match count and snippet. `Esc` clears it |
| `:q`    | Quit |

### Keys

| Key | Action |
|---|---|
| `j` / `↓`, `k` / `↑` | Move selection |
| `/` | Filter the current list as you type, k9s-style. Space-separated terms must all match name, id, last prompt, project path, git branch or harness (case-insensitive); `harness:pi` (or `h:pi`) restricts to one agent. In the Project View it also matches the names of a project's sessions |
| `Enter` | Drill into the selected row (Context → Project → Session → Query) |
| `Esc` | Clear filter, or back out one view |
| `r` | Resume the selected session (`claude --resume <id>`) |
| `v` | Open the selected session's raw `.jsonl` in `$EDITOR` |
| `s` | Toggle between the Project View and the all-sessions list (newest first, with a PROJECT column) |
| `n` | Start a new session in the selected project's (Project View) or session's (Session View) directory, using that row's agent and profile. In the `all` context it first asks which agent (`c`laude, `p`i, codex `x`; `Enter` = the row's own) |
| `R` | Rename the selected session (a display-only label that takes precedence over the name Claude Code shows, stored in `~/.config/c9s/session-names.yaml` — never touches the underlying transcript or its session ID, so `--resume` keeps working) |
| `h` | Cycle the harness filter (all → claude → pi → codex); only when more than one harness is configured |
| `d` | Delete the selected session (asks for `y`/`n` confirmation) |
| `q` / `Ctrl+C` | Quit |

## Development

See [CLAUDE.md](./CLAUDE.md) for the project's working conventions —
notably that every feature ships with a Gherkin spec under `features/*.feature`
and matching [godog](https://github.com/cucumber/godog) step definitions.

```sh
go build -o c9s .     # build
go vet ./...           # static checks
go test ./...           # run the full BDD suite
go test -run TestConfigFeatures -v .   # run one feature area
go test -run TestHarnessFeatures -update .   # refresh screen snapshots in testdata/golden/
```

Session sources are pluggable `Harness` implementations (`harness.go`;
Claude Code is `harness_claude.go`). A context's optional `harness:` field
selects one and defaults to `claude`, so existing configs are unchanged.
Besides model-level steps, `features/harness.feature` drives the real program
via teatest (screen snapshots) and runs fake `claude` programs on `PATH` to
check how resume/new launch the agent.
