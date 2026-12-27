# internal/memory

The storage and retrieval layer behind `memoryctl`. It is hand-written SQL over `pgx/v5`, with no code generation.

- `store.go`: connection setup (`--db` or `MEMORY_DATABASE_URL`), schema init, items, links, refs, full-text search.
- `events.go`: the append-only event log.
- `chunks.go`: splits item text into chunks for search.
- `embedder.go`: the `hash` and `command` embedding providers.
- `sync.go`: brings the embeddings of a whole project up to date, in batches.
- `vector.go`: chunk storage, embeddings and semantic search (cosine similarity over `embedding_json`).
