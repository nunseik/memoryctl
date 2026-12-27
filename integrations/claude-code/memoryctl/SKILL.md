---
name: memoryctl
description: Load and record durable project memory (decisions and their reasons, blockers, tasks, checkpoints) with the memoryctl CLI. Use at the start of meaningful work on this repository to load context for the topic, when a durable decision is made or changed, when a blocker appears or is resolved, and at the end of a session that produced durable progress.
---

# Project memory with memoryctl

The store is reached through `MEMORY_DATABASE_URL`. The project key for this repository is `<project-key>`.
Every command prints JSON.

## Before working

```bash
memoryctl context --project <project-key> --query "<topic of the task>"
```

Read the latest checkpoint, open blockers, recent decisions and active tasks it returns before changing code. Search
matches whole words without stemming, so query with base words ("limit", not "limiting"). For a specific earlier
record: `memoryctl search --project <project-key> --query "<words>" --compact`. To read an item in full by
its id (`#12`): `memoryctl show --project <project-key> --id 12`.

## While working

Record only what the code and `git log` cannot show. Search first so you do not create duplicates.

| Situation | Command |
|---|---|
| A durable decision | `memoryctl decision --project <project-key> --created-by claude --title "..." --body "<why>"` |
| A decision changes | `memoryctl add --project <project-key> --type decision --status verified --supersedes <old id> --created-by claude --title "..." --body "..."` (marks `<old id>` as `superseded` in the same transaction) |
| A blocker | `memoryctl blocker --project <project-key> --created-by claude --title "..." --body "<next action>"` |
| A blocker or task is done | `memoryctl status --project <project-key> --id <id> --status resolved` |
| A follow-up not tracked elsewhere | `memoryctl task --project <project-key> --created-by claude --title "..."` |
| A non-obvious finding | `memoryctl note --project <project-key> --created-by claude --title "..." --body "..."` |
| Point an item at code | `memoryctl ref --project <project-key> --item <id> --kind file --path <path>` |

Do not record progress narration, test runs or anything a diff already says.

## At the end

If the session produced durable progress, add one checkpoint: the verified state, open blockers and the next step, with
item ids.

```bash
memoryctl checkpoint --project <project-key> --created-by claude \
  --title "<state in a few words>" \
  --body "Done: ... Blocked: ... (#id). Next: ... (#id)."
```
