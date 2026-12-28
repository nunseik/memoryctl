# memoryctl

[![CI](https://github.com/nunseik/memoryctl/actions/workflows/ci.yml/badge.svg)](https://github.com/nunseik/memoryctl/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/nunseik/memoryctl)](https://github.com/nunseik/memoryctl/releases)
[![License: MIT](https://img.shields.io/github/license/nunseik/memoryctl)](LICENSE)

**Your coding agent forgets why.** It can read the code and `git log`, but not the reason you rejected the obvious
approach last week, so it suggests it again.

memoryctl gives Claude Code, Codex and other coding agents a shared project memory: decisions and their reasons,
blockers, open tasks, and where the last session stopped. It is a Go CLI and MCP server that keeps everything in your
own PostgreSQL.

[Quickstart](#quickstart) · [Agent setup](docs/agent-setup.md) · [Example session](docs/example-session.md) ·
[Contributing](#contributing) · [Roadmap](https://github.com/nunseik/memoryctl/issues/6)

![Terminal demo: Claude Code records a decision with its reason, and the next day Codex loads it with memoryctl context, along with a blocker, a task and a checkpoint](assets/demo.gif)

## What it looks like

On Monday, Claude Code adds rate limiting to an API. Before it stops, it records what the code cannot show:

```bash
memoryctl decision --project acme-api --created-by claude \
  --title "Rate-limit per API key with a token bucket" \
  --body "Fixed windows let clients send 2x the limit across a window edge. Per key, not per IP: customers share NAT egress."
```

It also leaves a blocker, a task and a checkpoint. On Tuesday, Codex starts cold on the same task and asks for context:

```console
$ memoryctl context --project acme-api --query "rate limit" --format text
Latest checkpoint:
  #4  checkpoint/active  Rate limiter in place, load test blocked

Open blockers:
  #2  blocker/blocked    Staging Redis is shared with the billing service

Recent decisions:
  #1  decision/verified  Rate-limit per API key with a token bucket

Active tasks:
  #3  task/open          Add a 429 response test for the bulk endpoint
```

Codex knows what was decided, what is blocked and what comes next. By default the output is compact JSON for agents,
which also carries a short summary of each item, such as the reason for the decision.

When a decision changes, the new one supersedes the old one. `context` then shows only the current decision, and the
history stays in the database. [The example session](docs/example-session.md) follows this story to the end.

## Why not just `CLAUDE.md` or `AGENTS.md`?

Keep using them for stable rules: they are the right place for "run the tests before committing". They work less well
for knowledge that grows and changes with every session.

| | `CLAUDE.md` / `AGENTS.md` | memoryctl |
|---|---|---|
| **What gets loaded** | The whole file, every session | The state of the project, narrowed to the task |
| **When a decision changes** | Someone edits the text | The new decision supersedes the old one, and both are kept |
| **Blockers and tasks** | Text that goes stale | Items with a status, which leave `context` when resolved |
| **Several agents** | Often one file per tool | One store, and each item can say who wrote it |
| **Looking something up** | Read the file | Full-text search, and optional semantic search |

## Used on a real project

memoryctl was used daily for seven months (April to November 2026) on a production project, where Codex, Claude and its
author wrote 799 items. It was open-sourced after that, and many features since then come from gaps found in real use.

**It is local-first.** memoryctl listens on no network port and calls no external API. Your memory stays in your
database, and your agent sees only what it asks for.

## Quickstart

You need PostgreSQL 14+. The compose file below runs one in Docker (Docker Desktop, Colima, OrbStack, ...).

**1. Install.** Download a binary for macOS, Linux or Windows from the
[releases page](https://github.com/nunseik/memoryctl/releases), or build it with Go 1.25+:

```bash
go install github.com/nunseik/memoryctl/cmd/memoryctl@latest
```

**2. Start PostgreSQL and create the schema.**

```bash
curl -fsSLO https://raw.githubusercontent.com/nunseik/memoryctl/main/docker-compose.yml
docker compose up -d --wait

export MEMORY_DATABASE_URL=postgres://memory:memory@localhost:5433/memory   # add this to your shell profile
memoryctl init
```

**3. Connect your agent.** Run this in your repository, with a project key of your choice instead of `my-project`:

```bash
# Claude Code
claude mcp add memoryctl -- memoryctl mcp --project my-project

# Codex
codex mcp add memoryctl --env "MEMORY_DATABASE_URL=$MEMORY_DATABASE_URL" -- memoryctl mcp --project my-project
```

**4. Try it.** Start a new session and ask your agent to record a decision and the reason for it. Then read it back:

```bash
memoryctl context --project my-project --format text
```

**5. Make it a habit.** Agents use memory reliably only when their instructions say so. Add the
[short snippet](docs/agent-setup.md#shorter-instructions) to your `CLAUDE.md` or `AGENTS.md`.

If something does not work, run `memoryctl doctor --project my-project`. It checks each part of the setup and says how
to fix what is wrong.

No MCP? Agents can also run the CLI directly. [Agent setup](docs/agent-setup.md) covers that, a
[Claude Code skill](integrations/claude-code/memoryctl/SKILL.md) and a
[workflow template](docs/MEMORY_WORKFLOW.md) with rules for what to record.

## Everyday commands

| Command | What it does |
|---|---|
| `context --query text` | Load the latest checkpoint, blockers, decisions and tasks for a topic |
| `decision`, `blocker`, `task`, `note`, `checkpoint` | Record an item |
| `search --query text` | Find items by their words |
| `show --id n` | Read one item in full, with its links and refs |
| `status --id n --status resolved` | Close a blocker or task |
| `doctor` | Check the setup |

All of them take `--project <key>`. The [command reference](cmd/memoryctl/README.md) has the rest: linking items to each
other and to code, importing an existing handoff document, and
[semantic search](cmd/memoryctl/README.md#embeddings-workflow) with a local model you choose. The data model is in
[`schema/README.md`](schema/README.md).

## Limitations

- **Agents are imperfect users.** In long sessions they record too much, or skip the closing checkpoint. Short
  instructions help, and so does reviewing `memoryctl list` now and then.
- **PostgreSQL is required.** A SQLite backend for zero-setup use is
  [open for design discussion](https://github.com/nunseik/memoryctl/issues/5).
- **Full-text search does not stem.** It works in any language, but `limiting` does not match `limit`. Query with base
  words.
- **Semantic search scans in memory.** That is fine for thousands of chunks, not for millions.
- **No access control.** Anyone who can connect to the database can read and write every project in it.

## Contributing

memoryctl is young, so there is room to shape it. Several features came from outside contributors, including much of the
MCP server. Good ways to start:

- **Try it on your project** and [open an issue](https://github.com/nunseik/memoryctl/issues/new) about whatever was
  confusing, missing or broken. This is as useful as code.
- **Pick a [good first issue](https://github.com/nunseik/memoryctl/labels/good%20first%20issue).** They are small and say
  where to start.
- **Take on something bigger** from the [help wanted](https://github.com/nunseik/memoryctl/labels/help%20wanted) issues,
  such as the [SQLite backend](https://github.com/nunseik/memoryctl/issues/5) or an
  [HTTP embedder](https://github.com/nunseik/memoryctl/issues/35) for Ollama and LM Studio. Comment with your plan first.

[CONTRIBUTING.md](CONTRIBUTING.md) has the details, and the [roadmap](https://github.com/nunseik/memoryctl/issues/6)
shows where the project is going. Contributions made with coding agents are welcome, as long as you understand and
tested what you submit.

### Development

You need Go 1.25+. The unit and CLI tests run without a database:

```bash
git clone https://github.com/nunseik/memoryctl && cd memoryctl
go test ./...
```

To include the PostgreSQL integration tests:

```bash
docker compose up -d --wait
MEMORYCTL_TEST_DATABASE_URL=postgres://memory:memory@localhost:5433/memory go test ./...
```

### Thanks

Thanks to [@nieldakarla](https://github.com/nieldakarla), [@supercowmoo](https://github.com/supercowmoo),
[@Sunny-200](https://github.com/Sunny-200), [@NginxL](https://github.com/NginxL) and
[@Anshieee](https://github.com/Anshieee) for their contributions.

## License

[MIT](LICENSE)
