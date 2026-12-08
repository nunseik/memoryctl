CREATE SCHEMA IF NOT EXISTS ops_memory;

CREATE OR REPLACE FUNCTION ops_memory.set_updated_at()
RETURNS trigger AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION ops_memory.set_memory_item_search_document()
RETURNS trigger AS $$
BEGIN
    NEW.search_document := to_tsvector(
        'simple',
        COALESCE(NEW.title, '') || ' ' ||
        COALESCE(NEW.summary, '') || ' ' ||
        COALESCE(NEW.body_md, '') || ' ' ||
        COALESCE(NEW.platform, '') || ' ' ||
        COALESCE(NEW.area, '') || ' ' ||
        array_to_string(COALESCE(NEW.tags, '{}'::TEXT[]), ' ')
    );
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION ops_memory.set_memory_chunk_search_document()
RETURNS trigger AS $$
BEGIN
    NEW.chunk_search := to_tsvector('simple', COALESCE(NEW.chunk_text, ''));
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TABLE IF NOT EXISTS ops_memory.memory_items (
    id                  BIGSERIAL PRIMARY KEY,
    project_key         TEXT NOT NULL,
    item_type           TEXT NOT NULL CHECK (item_type IN (
        'checkpoint',
        'decision',
        'task',
        'issue',
        'blocker',
        'verification',
        'state_snapshot',
        'artifact',
        'feature',
        'note'
    )),
    status              TEXT NOT NULL DEFAULT 'open' CHECK (status IN (
        'open',
        'active',
        'blocked',
        'watching',
        'proposed',
        'resolved',
        'verified',
        'superseded',
        'archived'
    )),
    title               TEXT NOT NULL,
    slug                TEXT,
    summary             TEXT,
    body_md             TEXT NOT NULL DEFAULT '',
    platform            TEXT,
    area                TEXT,
    priority            SMALLINT,
    confidence          TEXT CHECK (confidence IN ('low', 'medium', 'high')),
    tags                TEXT[] NOT NULL DEFAULT '{}'::TEXT[],
    branch              TEXT,
    head_sha            TEXT,
    source_kind         TEXT NOT NULL DEFAULT 'manual' CHECK (source_kind IN (
        'manual',
        'handoff_import',
        'session_compaction',
        'api',
        'system'
    )),
    created_by          TEXT NOT NULL DEFAULT 'unknown',
    assigned_to         TEXT,
    supersedes_item_id  BIGINT REFERENCES ops_memory.memory_items(id) ON DELETE SET NULL,
    checkpointed_at     TIMESTAMPTZ,
    metadata            JSONB NOT NULL DEFAULT '{}'::JSONB,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    resolved_at         TIMESTAMPTZ,
    archived_at         TIMESTAMPTZ,
    search_document     TSVECTOR NOT NULL DEFAULT ''::TSVECTOR
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_memory_items_project_slug
    ON ops_memory.memory_items(project_key, slug)
    WHERE slug IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_memory_items_project_type_status
    ON ops_memory.memory_items(project_key, item_type, status, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_memory_items_project_platform_area
    ON ops_memory.memory_items(project_key, platform, area, updated_at DESC);

CREATE INDEX IF NOT EXISTS idx_memory_items_tags
    ON ops_memory.memory_items USING GIN(tags);

CREATE INDEX IF NOT EXISTS idx_memory_items_metadata
    ON ops_memory.memory_items USING GIN(metadata);

CREATE INDEX IF NOT EXISTS idx_memory_items_search_document
    ON ops_memory.memory_items USING GIN(search_document);

DROP TRIGGER IF EXISTS trg_memory_items_updated_at ON ops_memory.memory_items;
CREATE TRIGGER trg_memory_items_updated_at
    BEFORE UPDATE ON ops_memory.memory_items
    FOR EACH ROW
    EXECUTE FUNCTION ops_memory.set_updated_at();

DROP TRIGGER IF EXISTS trg_memory_items_search_document ON ops_memory.memory_items;
CREATE TRIGGER trg_memory_items_search_document
    BEFORE INSERT OR UPDATE ON ops_memory.memory_items
    FOR EACH ROW
    EXECUTE FUNCTION ops_memory.set_memory_item_search_document();

CREATE TABLE IF NOT EXISTS ops_memory.memory_links (
    id                  BIGSERIAL PRIMARY KEY,
    project_key         TEXT NOT NULL,
    from_item_id        BIGINT NOT NULL REFERENCES ops_memory.memory_items(id) ON DELETE CASCADE,
    to_item_id          BIGINT NOT NULL REFERENCES ops_memory.memory_items(id) ON DELETE CASCADE,
    link_type           TEXT NOT NULL CHECK (link_type IN (
        'relates_to',
        'blocks',
        'blocked_by',
        'caused_by',
        'fixes',
        'validates',
        'implements',
        'duplicates',
        'supersedes',
        'spawned_from'
    )),
    metadata            JSONB NOT NULL DEFAULT '{}'::JSONB,
    created_by          TEXT NOT NULL DEFAULT 'unknown',
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (from_item_id, to_item_id, link_type)
);

CREATE INDEX IF NOT EXISTS idx_memory_links_project_from
    ON ops_memory.memory_links(project_key, from_item_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_memory_links_project_to
    ON ops_memory.memory_links(project_key, to_item_id, created_at DESC);

CREATE TABLE IF NOT EXISTS ops_memory.memory_events (
    id                  BIGSERIAL PRIMARY KEY,
    project_key         TEXT NOT NULL,
    item_id             BIGINT NOT NULL REFERENCES ops_memory.memory_items(id) ON DELETE CASCADE,
    event_type          TEXT NOT NULL CHECK (event_type IN (
        'created',
        'updated',
        'status_changed',
        'linked',
        'commented',
        'verified',
        'imported',
        'archived'
    )),
    actor               TEXT NOT NULL DEFAULT 'unknown',
    summary             TEXT,
    payload             JSONB NOT NULL DEFAULT '{}'::JSONB,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_memory_events_project_item_created
    ON ops_memory.memory_events(project_key, item_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_memory_events_project_type_created
    ON ops_memory.memory_events(project_key, event_type, created_at DESC);

CREATE TABLE IF NOT EXISTS ops_memory.memory_refs (
    id                  BIGSERIAL PRIMARY KEY,
    project_key         TEXT NOT NULL,
    item_id             BIGINT NOT NULL REFERENCES ops_memory.memory_items(id) ON DELETE CASCADE,
    ref_kind            TEXT NOT NULL CHECK (ref_kind IN (
        'file',
        'symbol',
        'commit',
        'doc',
        'test',
        'log',
        'issue',
        'url'
    )),
    label               TEXT,
    repo_path           TEXT,
    symbol_name         TEXT,
    commit_sha          TEXT,
    line_start          INTEGER,
    line_end            INTEGER,
    external_url        TEXT,
    metadata            JSONB NOT NULL DEFAULT '{}'::JSONB,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_memory_refs_project_item
    ON ops_memory.memory_refs(project_key, item_id, ref_kind, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_memory_refs_repo_path
    ON ops_memory.memory_refs(project_key, repo_path, created_at DESC);

CREATE TABLE IF NOT EXISTS ops_memory.memory_chunks (
    id                  BIGSERIAL PRIMARY KEY,
    project_key         TEXT NOT NULL,
    item_id             BIGINT NOT NULL REFERENCES ops_memory.memory_items(id) ON DELETE CASCADE,
    chunk_index         INTEGER NOT NULL,
    chunk_text          TEXT NOT NULL,
    token_estimate      INTEGER,
    embedding_model     TEXT,
    embedding_dimensions INTEGER,
    embedding_json      JSONB,
    metadata            JSONB NOT NULL DEFAULT '{}'::JSONB,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    chunk_search        TSVECTOR NOT NULL DEFAULT ''::TSVECTOR,
    UNIQUE (item_id, chunk_index)
);

ALTER TABLE ops_memory.memory_chunks
    ADD COLUMN IF NOT EXISTS embedding_dimensions INTEGER,
    ADD COLUMN IF NOT EXISTS embedding_json JSONB;

CREATE INDEX IF NOT EXISTS idx_memory_chunks_project_item
    ON ops_memory.memory_chunks(project_key, item_id, chunk_index);

CREATE INDEX IF NOT EXISTS idx_memory_chunks_search
    ON ops_memory.memory_chunks USING GIN(chunk_search);

DROP TRIGGER IF EXISTS trg_memory_chunks_search_document ON ops_memory.memory_chunks;
CREATE TRIGGER trg_memory_chunks_search_document
    BEFORE INSERT OR UPDATE ON ops_memory.memory_chunks
    FOR EACH ROW
    EXECUTE FUNCTION ops_memory.set_memory_chunk_search_document();

-- v0.2.0 backfill: earlier versions required a separate `status --status superseded`
-- call after `add --supersedes`, leaving historical superseded items active when a
-- live replacement already references them via supersedes_item_id.
-- Constrained to the same project_key because supersession is project-local and the
-- foreign key on supersedes_item_id does not enforce project_key equality.
UPDATE ops_memory.memory_items old
SET status = 'superseded'
WHERE old.status NOT IN ('superseded', 'archived')
  AND EXISTS (
    SELECT 1
    FROM ops_memory.memory_items new
    WHERE new.supersedes_item_id = old.id
      AND new.project_key = old.project_key
      AND new.status NOT IN ('superseded', 'archived')
  );
