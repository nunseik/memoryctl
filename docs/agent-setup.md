# Setting up agents

memoryctl only helps if agents use it at the right moments: load context before working, record decisions with their
reasons, close what is done, and leave one checkpoint. They do that when the instructions they always read tell them
to. This page gives you those instructions.

There are three pieces. Use the ones your tools support.

1. **A workflow file** in your repository: the rules for reading and writing memory.
   Start from [`MEMORY_WORKFLOW.md`](MEMORY_WORKFLOW.md).
2. **A short pointer** in the file your agent always loads (`CLAUDE.md`, `AGENTS.md`), so the rules apply without
   filling every session's context with them.
3. **Optionally, a Claude Code skill** that carries the commands, loaded only when memory is relevant.

Agents can run the CLI, or call memoryctl's tools through its [MCP server](#mcp-server). The workflow file and the
pointer are useful either way.

If something does not work, run `memoryctl doctor --project acme-api` first, in the environment your agent uses. It
checks the database, the schema, the project key and the embeddings, says how to fix each problem, and prints the
commands that add the MCP server for your project. It changes nothing.

## 1. Pick a project key and an environment

Choose one project key per repository (for example `acme-api`) and use it everywhere. Several repositories can share
one database; the key keeps them apart.

Every agent process needs `MEMORY_DATABASE_URL`. Set it in your shell profile or in your agent's environment settings,
not in a committed file if it contains a password.

## 2. Add the workflow file

Copy [`MEMORY_WORKFLOW.md`](MEMORY_WORKFLOW.md) to your repository root, replace `<project-key>`, and adjust the areas.
Keep it short: agents read it when they are about to write memory.

## 3. Point your agent at it

### Claude Code (`CLAUDE.md`)

```markdown
## Project memory

Before meaningful work, load context for the task:
`memoryctl context --project acme-api --query "<topic>"`.
Record durable decisions (with the reason), blockers and follow-up tasks with memoryctl, using `--created-by claude`,
and leave one checkpoint when a session produced durable progress. Follow `MEMORY_WORKFLOW.md` for what to record;
read it before writing memory, not at every session start.
```

### Codex and other agents that read `AGENTS.md`

```markdown
## Project memory

Before meaningful work, load context for the task:
`memoryctl context --project acme-api --query "<topic>"`.
Record durable decisions (with the reason), blockers and follow-up tasks with memoryctl, using `--created-by codex`,
and leave one checkpoint when a session produced durable progress. Follow `MEMORY_WORKFLOW.md` for what to record;
read it before writing memory, not at every session start.
```

Make sure the sandbox lets the agent reach the database: memoryctl needs a network connection to PostgreSQL, even on
`localhost`.

## 4. Optional: the Claude Code skill

[`integrations/claude-code/memoryctl/SKILL.md`](../integrations/claude-code/memoryctl/SKILL.md) holds the same rules
with the exact commands. Copy the `memoryctl` folder to `.claude/skills/` in your repository (or `~/.claude/skills/` for
all projects) and replace `<project-key>`. With the skill installed, the `CLAUDE.md` pointer can shrink to one line
("Use the memoryctl skill for project memory; project key `acme-api`.").

## MCP server

`memoryctl mcp` serves project memory as MCP tools, so an agent calls `context` or `record` directly instead of
building shell commands and parsing their output. Your MCP client starts it as a local process over stdin/stdout;
it listens on no port.

The server is started for one project, fixed with `--project`: every tool reads and writes that project, and an agent
cannot pass another one. It needs `MEMORY_DATABASE_URL` (or `--db`) like any other command, and does not create the
schema: run `memoryctl init` once first. Until then the server starts, but every tool call returns an error that says so.

| Tool | Use it to |
|---|---|
| `context` | load the latest checkpoint, open blockers, recent decisions and active tasks before working |
| `search` | find an earlier decision, blocker or task by its words; returns summaries, or full items with `full` |
| `semantic_search` | find items by meaning, when the exact words are unknown; only with an [embedding model](#semantic-search) |
| `get` | read one item in full by its ID, with its links and refs |
| `record` | create a decision, blocker, task, note or checkpoint, superseding an old decision if needed |
| `set_status` | resolve a blocker or task, or archive an item that no longer applies |
| `link` | relate two items, for example a task that `fixes` a blocker |
| `ref` | point an item at a file, symbol, commit, test, log, issue or URL |

### Claude Code

```bash
claude mcp add memoryctl -- memoryctl mcp --project acme-api
claude mcp get memoryctl          # Status: ✔ Connected
```

The server inherits the environment Claude Code was started in, so `MEMORY_DATABASE_URL` from your shell profile is
enough. Otherwise pass it with `-e MEMORY_DATABASE_URL=...` before `--`. By default `claude mcp add` stores the server in
your local config, for this project only; `--scope project` writes it to a `.mcp.json` file to commit for your team, so keep passwords out of
it.

### Codex

```bash
codex mcp add memoryctl --env MEMORY_DATABASE_URL=postgres://memory:memory@localhost:5433/memory \
  -- memoryctl mcp --project acme-api
```

or, in `~/.codex/config.toml`:

```toml
[mcp_servers.memoryctl]
command = "memoryctl"
args = ["mcp", "--project", "acme-api"]

[mcp_servers.memoryctl.env]
MEMORY_DATABASE_URL = "postgres://memory:memory@localhost:5433/memory"
```

Pass the URL explicitly: do not rely on Codex forwarding your shell environment to the server.

### Read-only

`memoryctl mcp --project acme-api --read-only` registers only `context`, `search`, `get` and, if configured,
`semantic_search`. Use it for an agent that should use memory but not change it, such as a reviewer. Without it,
clients that ask before each tool call still let you approve every write.

### Semantic search

`search` needs the exact words. With a local embedding model, the server also offers `semantic_search`, which finds
items by meaning. Set up the command as described in
[the embeddings section](../cmd/memoryctl/README.md#embeddings-workflow), choose a label for the model, and start the
server with it:

```bash
export MEMORY_EMBEDDING_COMMAND="python3 /path/to/embed.py"
claude mcp add memoryctl -- memoryctl mcp --project acme-api --embedding-model e5-small
```

The server needs `MEMORY_EMBEDDING_COMMAND` in its environment too: in Codex, add it next to `MEMORY_DATABASE_URL`.
Without `--embedding-model` the tool is not offered. Every call runs the command, so a script that loads the model each
time makes each search slow; keep the model in a small local server instead.

The tool always returns the closest items, even if none is relevant, and superseded items are included. Scores only
order the results: with some models, good and irrelevant matches score almost the same.

The server keeps the embeddings up to date by itself: after its first tool call and after every `record`, it embeds
what is new or changed in the background. Run `embed-sync --all` by hand only:

- to switch models. The server never replaces embeddings that have another label: it logs the reason to stderr and
  leaves them alone.
- when every server for the project runs with `--read-only`, which writes nothing. Run it regularly then, for example
  from a scheduled job.

`memoryctl doctor --project acme-api --embedding-model e5-small` tells you how many items are missing or outdated, and
tests the embedding command. If the command fails, the other tools keep working and the server tries again
later, or soon after the next `record`.

Known limits:

- An item recorded just before the session ends may be embedded only in the next session.
- Servers and `embed-sync --all` take a PostgreSQL advisory lock, so that only one of them embeds a project at a time.
  These locks do not work through PgBouncer in transaction mode: connect to PostgreSQL directly.

### Shorter instructions

The tools carry the rules for what to record in their descriptions, so the pointer in `CLAUDE.md` or `AGENTS.md` can
be short:

```markdown
## Project memory

Use the memoryctl MCP tools for project memory. Call `context` with the topic before meaningful work, pass
`created_by: claude` (in `AGENTS.md`, your agent's name, such as `codex`) to `record` and `link`, and leave one
checkpoint when a session produced durable progress.
```

Keep `MEMORY_WORKFLOW.md` if you want project-specific rules, such as your areas or what counts as a decision.

### Try it

Start a new session in the repository and ask the agent to load project memory for a topic. It calls `context`. Then
ask it to record a decision; it calls `record`, and `memoryctl list --project acme-api` shows the new item.

## What good memory looks like

- **Decisions carry their reason.** "Token bucket per API key" is half a record; "because fixed windows let clients
  burst at window edges, and customers share NAT egress" is what stops the next agent from reverting it.
- **Changes supersede.** A new decision points at the old one (`--supersedes`), and the old one is marked
  `superseded`, so `context` shows only the current one.
- **Blockers get closed.** A resolved blocker that stays `blocked` misleads every later session.
- **One checkpoint per productive session**, written for the next reader: what is verified, what is blocked, what is
  next, with item ids.
- **No journals.** If `git log` or the diff already says it, it does not belong in memory.

See [example-session.md](example-session.md) for two sessions that follow these rules.

## Known failure modes

Agents follow these instructions imperfectly, especially in long sessions:

- they over-record (progress notes, test results, one item per small step);
- they skip recording, most often the closing checkpoint and resolving blockers;
- they create a new decision instead of superseding the old one.

Short instructions in the always-loaded file help more than long ones. Reviewing `memoryctl list --project <key>` now
and then, and resolving or archiving stale items, keeps `context` useful.
