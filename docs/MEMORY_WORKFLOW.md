# Project memory

<!--
Template. Copy this file into your repository (for example as MEMORY_WORKFLOW.md),
replace <project-key>, and point CLAUDE.md / AGENTS.md at it. See docs/agent-setup.md.
-->

Durable project knowledge lives in a memoryctl store (PostgreSQL schema `ops_memory`). The connection comes from
`MEMORY_DATABASE_URL`. Use the project key `<project-key>` in every command. Use `--area` for workstreams (for example
`api`, `web`, `infra`) and `--created-by` with your agent name (`claude`, `codex`, ...).

## Start of meaningful work

Load compact, task-specific context before implementing or investigating:

```bash
memoryctl context --project <project-key> --query "<topic>"
```

Use `memoryctl search --project <project-key> --query "<words>" --compact` to look for a specific earlier decision,
blocker or task. Search matches whole words without stemming: search for `limit`, not `limiting`. To read an item in
full by its id (`#12`), use `memoryctl show --project <project-key> --id 12`.

## What to record

Record only what a future contributor would need and could not recover from the code or `git log`:

- durable decisions, with the reason (`decision --body "..."`);
- non-obvious bugs, their root cause, and how to avoid them again (`note`);
- unresolved blockers and their next action (`blocker`);
- concrete follow-up tasks that are not tracked elsewhere (`task`).

Search before creating a record. If a decision changes, record the new one with `add --type decision --supersedes <old id>`
(which marks `<old id>` as `superseded` in the same transaction); do not leave two live versions. Close blockers and
tasks with `status --status resolved`. Memory is not a progress log, a changelog or CI history.

## End of meaningful work

Add one concise checkpoint when the session produced durable progress: the verified state, any open blocker or watch
item, and the next step. Refer to items by id (`#12`). Skip routine start/end checkpoints that only restate the task.

```bash
memoryctl checkpoint --project <project-key> --created-by <agent> \
  --title "<state in a few words>" \
  --body "Done: ... Blocked: ... (#id). Next: ... (#id)."
```
