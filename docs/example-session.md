# Example: two sessions on one task

An invented project, `acme-api`, and two agent sessions on the same task: rate limiting a bulk endpoint that a few
clients keep overloading. Session 1 is Claude Code, session 2 is Codex a day later. Every output below is real
memoryctl output, shortened where noted.

```bash
export MEMORY_DATABASE_URL=postgres://memory:memory@localhost:5433/memory
memoryctl init
```

## Session 1

The agent loads context for the task. The project is new, so there is nothing yet:

```console
$ memoryctl context --project acme-api --query "rate limit"
{
  "project_key": "acme-api",
  "query": "rate limit",
  "mode": "compact",
  "open_blockers": [],
  "recent_decisions": [],
  "active_tasks": []
}
```

It implements a token bucket and records the decision **with the reason**, which is the part the code cannot show:

```console
$ memoryctl decision --project acme-api --created-by claude --area api \
    --title "Rate-limit per API key with a token bucket" \
    --summary "Token bucket per key: 100 requests burst, refill 10/s." \
    --body "Fixed one-minute windows let a client send 2x the limit across a window edge, which is what overloaded the bulk endpoint. A token bucket smooths that. Per key, not per IP: several customers share NAT egress."
{
  "id": 1,
  "project_key": "acme-api",
  "item_type": "decision",
  "status": "verified",
  "title": "Rate-limit per API key with a token bucket",
  ...
}

$ memoryctl ref --project acme-api --item 1 --kind file \
    --path internal/ratelimit/bucket.go --label "token bucket implementation"
```

The load test cannot run, and one follow-up is left:

```console
$ memoryctl blocker --project acme-api --created-by claude --area api \
    --title "Staging Redis is shared with the billing service" \
    --body "Load tests against staging also hit billing's keys. Need a dedicated Redis DB index or instance before load testing."
{ "id": 2, "item_type": "blocker", "status": "blocked", ... }

$ memoryctl task --project acme-api --created-by claude --area api \
    --title "Add a 429 response test for the bulk endpoint"
{ "id": 3, "item_type": "task", "status": "open", ... }
```

One checkpoint closes the session: what is verified, what is blocked, what is next, with ids:

```console
$ memoryctl checkpoint --project acme-api --created-by claude --area api \
    --title "Rate limiter: token bucket in place, load test blocked" \
    --body "Done: token bucket per API key in internal/ratelimit (unit tests pass). Blocked: load test (shared staging Redis, #2). Next: 429 test for the bulk endpoint (#3)."
{ "id": 4, "item_type": "checkpoint", "status": "active", ... }
```

## Session 2

A different agent starts cold. One command gives it the state of the task, in about 1.5 KB of JSON:

```console
$ memoryctl context --project acme-api --query "rate limit"
{
  "project_key": "acme-api",
  "query": "rate limit",
  "mode": "compact",
  "latest_checkpoint": {
    "id": 4,
    "item_type": "checkpoint",
    "status": "active",
    "title": "Rate limiter: token bucket in place, load test blocked",
    "summary": "Done: token bucket per API key in internal/ratelimit (unit tests pass). Blocked: load test (shared staging Redis, #2). Next: 429 test for the bulk endpoint (#3).",
    "area": "api",
    "tags": ["checkpoint"]
  },
  "open_blockers": [
    {
      "id": 2,
      "item_type": "blocker",
      "status": "blocked",
      "title": "Staging Redis is shared with the billing service",
      "summary": "Load tests against staging also hit billing's keys. Need a dedicated Redis DB index or instance before load testing.",
      "area": "api",
      "tags": ["blocker"]
    }
  ],
  "recent_decisions": [
    {
      "id": 1,
      "item_type": "decision",
      "status": "verified",
      "title": "Rate-limit per API key with a token bucket",
      "summary": "Token bucket per key: 100 requests burst, refill 10/s.",
      "area": "api",
      "tags": ["decision"]
    }
  ],
  "active_tasks": [
    {
      "id": 3,
      "item_type": "task",
      "status": "open",
      "title": "Add a 429 response test for the bulk endpoint",
      "area": "api",
      "tags": ["task"]
    }
  ]
}
```

It gets a dedicated Redis for staging and closes the blocker:

```console
$ memoryctl status --project acme-api --id 2 --status resolved
{ "id": 2, "item_type": "blocker", "status": "resolved", "resolved_at": "...", ... }
```

The load test shows the single bucket size throttles paying customers. The decision changes, so the new one
**supersedes** the old one instead of sitting next to it (`--supersedes` inserts the new item and marks `#1` as
`superseded` in the same transaction):

```console
$ memoryctl add --project acme-api --type decision --status verified --created-by codex --area api \
    --supersedes 1 \
    --title "Rate-limit per API key with a token bucket sized by plan tier" \
    --summary "Free: 20 burst, 2/s. Pro: 100 burst, 10/s. Replaces #1." \
    --body "Same token bucket per key as #1 (fixed windows allowed edge bursts; per key because customers share NAT egress). The single 100/10 size throttled Pro customers' batch jobs in the load test, so size now depends on the plan."
{ "id": 5, "item_type": "decision", "status": "verified", "supersedes_item_id": 1, ... }

$ memoryctl checkpoint --project acme-api --created-by codex --area api \
    --title "Rate limiter: load tested, buckets sized by plan" \
    --body "Done: dedicated staging Redis (#2 resolved); load test passed with per-plan buckets (#5 replaces #1). Next: 429 test for the bulk endpoint (#3)."
```

## What the next session sees

The resolved blocker and the superseded decision are gone from the context; the open task carries over:

```console
$ memoryctl context --project acme-api --query "rate limit"
{
  "project_key": "acme-api",
  "query": "rate limit",
  "mode": "compact",
  "latest_checkpoint": {
    "id": 6,
    "item_type": "checkpoint",
    "status": "active",
    "title": "Rate limiter: load tested, buckets sized by plan",
    "summary": "Done: dedicated staging Redis (#2 resolved); load test passed with per-plan buckets (#5 replaces #1). Next: 429 test for the bulk endpoint (#3).",
    "area": "api",
    "tags": ["checkpoint"]
  },
  "open_blockers": [],
  "recent_decisions": [
    {
      "id": 5,
      "item_type": "decision",
      "status": "verified",
      "title": "Rate-limit per API key with a token bucket sized by plan tier",
      "summary": "Free: 20 burst, 2/s. Pro: 100 burst, 10/s. Replaces #1.",
      "area": "api"
    }
  ],
  "active_tasks": [
    {
      "id": 3,
      "item_type": "task",
      "status": "open",
      "title": "Add a 429 response test for the bulk endpoint",
      "area": "api",
      "tags": ["task"]
    }
  ]
}
```

The history is still there: `memoryctl list --project acme-api --type decision` returns both decisions, and
`memoryctl checkpoints --project acme-api` returns both checkpoints.
