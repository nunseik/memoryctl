# `memoryctl`

`memoryctl` is a local-first CLI for project memory: it stores the decisions, blockers, tasks and checkpoints of a
project in PostgreSQL, so coding agents (and people) can load a compact context before working instead of
rediscovering it.

It listens on no network port and calls no external service. `memoryctl mcp` serves the same memory to MCP clients
over stdin/stdout.

## Commands

- `init`: create the `ops_memory` schema (embedded in the binary; `--schema path` applies another file)
- `vector-init`: optional: add a `pgvector` column (needs the extension; see `schema/README.md`)
- `doctor`: check the setup for a project and print the fix for each problem (see [Doctor](#doctor))
- `context`: load a compact session summary with checkpoint, blockers, decisions, tasks, and optional relevant hits
- `add`: create a memory item
- `checkpoint`: create a session checkpoint quickly
- `decision`: record a durable decision quickly
- `blocker`: record a blocker quickly
- `task`: record a task quickly
- `note`: record a general note quickly
- `list`: list memory items with filters; with `--format text`, one line per item
- `chunk-items`: split memory items into searchable chunks
- `embed-sync`: generate/store embeddings for chunks; with `--all`, chunk and embed whatever is out of date
- `semantic-search`: search items by the similarity of their chunk embeddings; with `--compact`, short excerpts
- `search`: full-text search items; with `--compact`, short summaries instead of full items
- `show`: read one item by ID, with its links (in both directions) and refs
- `checkpoints`: list latest checkpoints; with `--format text`, one line per checkpoint
- `status`: update item status
- `link`: create a typed relationship between items
- `ref`: attach a file / symbol / commit / test / log / URL reference
- `import-handoff`: parse a Markdown handoff into a checkpoint plus linked section items
- `purge-imports`: safely delete imported handoff records by `source_kind`
- `rename-project`: move every record from one project key to another, in one transaction
- `mcp`: serve project memory as MCP tools over stdio (see [MCP server](#mcp-server))

## Text output

Commands print JSON. For reading in a terminal, `context`, `search`, `semantic-search`, `list` and `checkpoints`
accept `--format text`, which prints one line per item: ID, type, status and title.

```console
$ memoryctl search --project acme-api --query "rate limit" --format text
#5  decision/verified  Rate-limit per API key with a token bucket sized by plan tier
#3  task/open          Add a 429 response test for the bulk endpoint

$ memoryctl list --project acme-api --type decision --format text
#5  decision/verified    Rate-limit per API key with a token bucket sized by plan tier
#1  decision/superseded  Rate-limit per API key with a token bucket

$ memoryctl checkpoints --project acme-api --limit 1 --format text
#4  checkpoint/active  Rate limiter in place, load test blocked
```

Open an item with `show --id 5`. `context` groups the lines under headings, and leaves out empty groups. `list` and
`checkpoints` print a flat list; when there are no items they print `No results.`. `--compact` changes nothing in
text output, and `context --full` cannot be combined with it.

## Database selection

- `--db url`, accepted by every command, wins.
- Otherwise `MEMORY_DATABASE_URL`.
- Otherwise memoryctl stops with an error. It does not read `DATABASE_URL`: that usually points at your application's
  database, and `init` would create the `ops_memory` schema there.

## Example

```bash
export MEMORY_DATABASE_URL=postgres://memory:memory@localhost:5433/memory
memoryctl init
memoryctl context --project acme-api --query "rate limiting"
memoryctl context --project acme-api --query "rate limiting" --full
memoryctl checkpoint \
  --project acme-api \
  --title "Rate limiter: token bucket in place, load test blocked"
memoryctl decision \
  --project acme-api \
  --title "Use a token bucket per API key" \
  --body "Fixed windows let clients burst at window edges; a token bucket smooths that."
memoryctl blocker \
  --project acme-api \
  --title "Staging Redis is shared with another team"
memoryctl task \
  --project acme-api \
  --title "Add a 429 response test for the bulk endpoint"
memoryctl add \
  --project acme-api \
  --type note \
  --title "Load test numbers before the refactor" \
  --status active \
  --tags perf,redis \
  --area rate-limiting
memoryctl search --project acme-api --query "token bucket" --compact
memoryctl show --project acme-api --id 12
memoryctl embed-sync --project acme-api --all --provider hash
memoryctl semantic-search --project acme-api --query "burst traffic" --provider hash
memoryctl import-handoff \
  --project acme-api \
  --file docs/HANDOFF.md \
  --dry-run
memoryctl purge-imports --project acme-api --yes
memoryctl rename-project --from acme --to acme-api --yes
```

## Import behavior

- creates one `checkpoint` for the imported handoff
- creates one linked item per `##` / `###` section
- skips empty container-only headings so shell sections do not become noisy memory items
- attaches a file ref back to the source handoff for each imported item
- records an `imported` event for the checkpoint and imported sections
- supports `--dry-run` so you can inspect the plan before writing to PostgreSQL
- classifies each section with rules: built-in generic ones by default, or your own with `--rules file.json`

### Classification rules

Section rules match the section **heading**; the first match sets the item type, status and tags. A section that
matches no rule becomes an `active` note. Content rules match the heading **and body**; every match adds its tags, and
the first match that names an `area` or `platform` sets it. Matching ignores case and must start at a word boundary
(`decision` matches "Decisions"; `done` does not match "abandoned").

The built-in rules only look at headings: decision(s), blocker/blocked, implemented/done/shipped/completed, to
test/test next/to verify/verification, next step/todo/to do/follow-up, current state/current status/status. They
infer no tags, area or platform from content. A rules file replaces them entirely:

```json
{
  "sections": [
    { "match": ["decision"], "type": "decision", "status": "verified", "tags": ["decision"] },
    { "match": ["risk", "open question"], "type": "issue", "status": "watching" },
    { "match": ["next step", "todo"], "type": "task", "status": "proposed" }
  ],
  "content": [
    { "match": ["redis", "cache"], "tags": ["caching"], "area": "caching" },
    { "match": ["oauth", "login", "session token"], "tags": ["auth"], "area": "auth" },
    { "match": ["ios"], "platform": "ios" }
  ]
}
```

`type` and `status` must be values the schema allows (see the `CHECK` constraints in `schema/schema.sql`); the file is
validated before anything is written.

## Embeddings workflow

- run `embed-sync --all` to bring the embeddings of the whole project up to date, the first time and after every change;
  an [MCP server](#mcp-server) with `--embedding-model` does this by itself
- run `semantic-search` to retrieve similar items by cosine similarity: one hit per item, with its best chunk, so
  `--limit` counts items
- embeddings are stored in PostgreSQL even without `pgvector`
- `vector-init` is optional acceleration, not required for the workflow to work

### Keeping embeddings current

```bash
memoryctl embed-sync --project acme-api --all --provider command --model e5-small
```

- It chunks items that have no chunks or whose text changed, then embeds every chunk without an embedding from
  `--model`. A run with nothing to do embeds nothing, and changing an item's status does not re-embed it.
- It embeds `--batch-size` chunks (default 32) per call and stores each batch as it finishes. If a run stops, run it
  again to continue. The 30 s limit applies to each batch, not to the whole run; if a batch is too slow, use a smaller
  `--batch-size`.
- `--provider` is required, and `--model` too with `--provider command`, because it replaces embeddings of other models.
- It uses the default chunk size, so items chunked with another `chunk-items --max-chars` are chunked and embedded again.
- If another `embed-sync --all` or an MCP server is embedding the project, it says so on stderr and waits.
- It prints progress to stderr and a JSON summary to stdout.

For finer control, `chunk-items` rewrites the chunks of the items its filters select, dropping their embeddings, and
`embed-sync` without `--all` embeds one selection of chunks in one call. Both stop at 200 per run unless you pass
`--limit` and `--offset`.

### Providers

- `hash` (default): built in, offline, 1536 dimensions. It hashes words, so it finds shared vocabulary, not meaning.
  Use it to try the pipeline and in tests.
- `command`: runs any local command you give it (`--command` or `MEMORY_EMBEDDING_COMMAND`) through `sh -lc`. This is
  how you plug in a real model. memoryctl ships none and calls no external API.

### `command` provider contract

- memoryctl writes JSON to the command's stdin: `{"model":"<--model value>","dimensions":<n>,"texts":["...", "..."],"purpose":"passage"}`.
  `dimensions` is 0 unless `MEMORY_EMBEDDING_DIMENSIONS` is set. `purpose` is `"passage"` for `embed-sync` and
  `"query"` for `semantic-search`; commands that ignore unknown JSON fields keep working.
- The command writes JSON to stdout: `{"vectors":[[...], [...]]}`, one vector per text, in the same order.
- Vectors in one batch must all have the same length. Any length works; set `MEMORY_EMBEDDING_DIMENSIONS` to reject
  others. memoryctl normalizes them.
- Use the same `--provider`, `--command` and `--model` for `embed-sync` and `semantic-search`: vectors from different
  models are not comparable. `semantic-search` compares only embeddings stored under its own `--model` label, and
  stops with an error if the project has embeddings but none under that label. Give each model its own label: without
  `--model`, every command is labeled `external-command`.
- To switch models, run `embed-sync --all` with the new `--model`: it replaces the embeddings of any other model.
- The optional `vector-init` column is filled only by models that produce 1536-dimensional vectors; others work without
  it (see `schema/README.md`).

### Example: a local sentence-transformers model

A minimal embedder script, here with `intfloat/multilingual-e5-small` (384 dimensions, runs on CPU). Any model
`sentence-transformers` can load works the same way.

```python
#!/usr/bin/env python3
# embed.py: pip install sentence-transformers
import json, sys
from sentence_transformers import SentenceTransformer

request = json.load(sys.stdin)
model = SentenceTransformer("intfloat/multilingual-e5-small")
# e5 models expect different prefixes for queries and stored passages.
prefix = "query: " if request.get("purpose") == "query" else "passage: "
texts = [prefix + t for t in request["texts"]]
vectors = model.encode(texts, normalize_embeddings=True).tolist()
json.dump({"vectors": vectors}, sys.stdout)
```

```bash
export MEMORY_EMBEDDING_COMMAND="python3 /path/to/embed.py"
memoryctl embed-sync --project acme-api --all --provider command --model e5-small
memoryctl semantic-search --project acme-api --provider command --model e5-small --query "burst traffic"
```

The script loads the model on every call, which costs a few seconds. For many calls, run the model in a small local
HTTP server and make the command a `curl` to it.

If your script embedded every text the same way before `purpose` existed (an earlier version of this example used
`query: ` for both sides), re-embed what is already stored once you switch, or old and new chunks would use different
prefixes. The model label is what tells `--all` to embed again, so change it, and use the new one for searches too:

```bash
memoryctl embed-sync --project acme-api --all --provider command --model e5-small-v2
```

## Doctor

`memoryctl doctor --project <key>` checks the setup and prints one line per check, each starting with `ok`, `warn`,
`fail` or `skip`. It only reads from the database.

- **database**: it answers and has the schema.
- **project**: how many items the key has. With none, it lists similar keys, since a typo looks like an empty project.
- **embeddings**: the model labels in use. With `--embedding-model label`, also how many items `embed-sync --all` would
  update.
- **embedder**: with `--embedding-model label`, runs `MEMORY_EMBEDDING_COMMAND` on a short text and reports the time and
  the vector size.

It then prints the commands that add the MCP server to Claude Code and Codex. They refer to `MEMORY_DATABASE_URL` by
name, so the output holds no password.

The exit code is 1 if a check fails. Warnings, such as outdated embeddings, and optional parts that are not set up
leave it at 0.

## MCP server

`memoryctl mcp --project <key>` runs an [MCP](https://modelcontextprotocol.io) server over stdin/stdout, for an MCP
client such as Claude Code or Codex to start. Setup for both is in
[`docs/agent-setup.md`](../../docs/agent-setup.md#mcp-server).

Flags:

- `--project key` (required): the project every tool call reads and writes. Tools take no project argument, so an
  agent cannot reach another project.
- `--read-only`: register only the tools that change nothing: `context`, `search`, `get` and `semantic_search`.
- `--embedding-model label`: also register `semantic_search`. It needs the command in `MEMORY_EMBEDDING_COMMAND`. If the
  project has embeddings, use their label. Unless `--read-only` is set, the server embeds new and changed items in the
  background, but never replaces embeddings with another label
  ([details](../../docs/agent-setup.md#semantic-search)). The `hash` provider cannot be used here: it matches shared
  words, which `search` already does.
- `--db url`: as for every command; otherwise `MEMORY_DATABASE_URL`.

Tools, each returning the JSON the matching command prints:

| Tool | Matches | Registered with `--read-only` |
|---|---|---|
| `context` | `context [--query]` | yes |
| `search` | `search --query --compact [--type] [--status] [--limit]`; with `full`, the same without `--compact` | yes |
| `get` | `show --id` | yes |
| `semantic_search` | the `hits` of `semantic-search --query --compact [--type] [--status] [--limit]`; only with `--embedding-model` | yes |
| `record` | `decision`, `blocker`, `task`, `note`, `checkpoint`, with `supersedes` | no |
| `set_status` | `status --id --status` | no |
| `link` | `link --from --to --type [--created-by]` | no |
| `ref` | `ref --item --kind` with label, path, symbol, commit, lines and URL | no |

An item ID from another project gets the same error as a missing one. The server writes nothing but the protocol to
stdout; errors go to stderr.

## Daily workflow

- use `context` at the start of a work session
- use `checkpoint` once at the end of a session that produced durable progress (state, blockers, next step)
- use `decision` when something becomes a durable rule or direction
- use `blocker` for active risks or unresolved constraints
- use `task` for concrete next actions
- use `note` for smaller observations that do not deserve a stronger type
- keep any handoff file small and let PostgreSQL hold the detailed memory

## Context output

- `context` is compact by default to keep token cost low for session bootstrap
- use `context --full` only when you need full item bodies and metadata for deeper inspection
- `search --compact` returns items in the same compact form; plain `search` returns full items. The MCP `search` tool is
  compact unless called with `full`
- `semantic-search --compact` returns the same fields with a `score`, and an excerpt of the best chunk as `excerpt`
- in the compact form, an item without a summary gets a short excerpt of its body; read the whole item with `show --id`
