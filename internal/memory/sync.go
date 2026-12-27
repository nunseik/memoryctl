package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	DefaultEmbedBatchSize = 32
	syncItemPageSize      = 200
)

type SyncOptions struct {
	// BatchSize is the number of chunks per call to the embedder.
	BatchSize int
	// StepTimeout bounds each step, such as one batch, not the whole run.
	StepTimeout time.Duration
	// KeepOtherModels stops with ErrOtherModelEmbeddings, before changing
	// anything, if the project has embeddings from another model. Without it,
	// those are replaced.
	KeepOtherModels bool
	// Progress, if set, is called after each batch with the chunks embedded so far.
	Progress func(chunksEmbedded int)
}

// ErrOtherModelEmbeddings means a project has embeddings from another model
// than the one to sync.
var ErrOtherModelEmbeddings = errors.New("the project has embeddings from another model")

type SyncResult struct {
	ItemsChecked   int
	ItemsRechunked int
	ChunksEmbedded int
	// Dimensions is the size of the new vectors, or 0 if nothing was embedded.
	Dimensions int
}

// SyncEmbeddings brings the embeddings of a whole project up to date. It chunks
// items that have no chunks or whose text changed, then embeds every chunk that
// has no embedding from this embedder's model. Each batch is stored as it
// finishes, so running it again after an error continues where it stopped.
func (s *Store) SyncEmbeddings(ctx context.Context, projectKey string, embedder Embedder, options SyncOptions) (SyncResult, error) {
	var result SyncResult
	if options.KeepOtherModels {
		if err := s.checkNoOtherModels(ctx, projectKey, embedder.Name(), options.StepTimeout); err != nil {
			return result, err
		}
	}
	if err := s.rechunkChangedItems(ctx, projectKey, options.StepTimeout, &result); err != nil {
		return result, err
	}

	// Moving forward by ID ends the run even if another one is embedding the
	// same chunks with another model.
	var afterID int64
	for {
		done, err := s.syncBatch(ctx, projectKey, embedder, options, &afterID, &result)
		if done || err != nil {
			return result, err
		}
		if options.Progress != nil {
			options.Progress(result.ChunksEmbedded)
		}
	}
}

func (s *Store) checkNoOtherModels(ctx context.Context, projectKey string, model string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	labels, err := s.ListEmbeddingLabels(ctx, projectKey)
	if err != nil {
		return err
	}
	for _, label := range labels {
		if label.Model != model {
			return fmt.Errorf("%w: %q, not %q; nothing was changed. To switch models, run embed-sync --all with the new label", ErrOtherModelEmbeddings, label.Model, model)
		}
	}
	return nil
}

// TryLockSync takes the lock that keeps two processes from embedding the same
// project at once. If another one holds it, locked is false. The caller must
// call release when it is done; the lock also ends with the process.
//
// SyncEmbeddings does not take the lock itself: without it, overlapping runs
// are safe but embed the same chunks twice.
func (s *Store) TryLockSync(ctx context.Context, projectKey string) (release func(), locked bool, err error) {
	// The lock belongs to a session. A connection outside the pool cannot use
	// up a small pool while the sync needs it.
	conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig)
	if err != nil {
		return nil, false, fmt.Errorf("connect to lock the embedding sync: %w", err)
	}
	const closeTimeout = 5 * time.Second
	closeConn := func() {
		// Not ctx: it may be cancelled already.
		closeCtx, cancel := context.WithTimeout(context.Background(), closeTimeout)
		defer cancel()
		conn.Close(closeCtx)
	}

	key := "memoryctl embedding sync: " + projectKey
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, key).Scan(&locked); err != nil {
		closeConn()
		return nil, false, fmt.Errorf("lock the embedding sync: %w", err)
	}
	if !locked {
		closeConn()
		return nil, false, nil
	}
	return func() {
		// Closing the connection releases the lock too, but only once the
		// server notices.
		unlockCtx, cancel := context.WithTimeout(context.Background(), closeTimeout)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key)
		closeConn()
	}, true, nil
}

// CountItemsToSync returns how many items SyncEmbeddings would update for this
// model, without changing anything. Each step gets stepTimeout.
func (s *Store) CountItemsToSync(ctx context.Context, projectKey string, model string, stepTimeout time.Duration) (int, error) {
	outdated, err := s.listItemsToEmbed(ctx, projectKey, model, stepTimeout)
	if err != nil {
		return 0, err
	}
	var afterID int64
	for {
		items, chunkTexts, err := s.listItemsWithChunkTexts(ctx, projectKey, afterID, stepTimeout)
		if err != nil {
			return 0, err
		}
		if len(items) == 0 {
			return len(outdated), nil
		}
		for _, item := range items {
			if !sameChunkTexts(ChunkItem(item, DefaultChunkMaxChars), chunkTexts[item.ID]) {
				outdated[item.ID] = true
			}
			afterID = item.ID
		}
	}
}

// listItemsToEmbed returns the items with a chunk that listChunksToEmbed selects.
func (s *Store) listItemsToEmbed(ctx context.Context, projectKey string, model string, timeout time.Duration) (map[int64]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT item_id
		FROM ops_memory.memory_chunks
		WHERE project_key = $1
		  AND (embedding_json IS NULL OR embedding_model IS DISTINCT FROM $2)
	`, projectKey, model)
	if err != nil {
		return nil, fmt.Errorf("list items to embed: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("list items to embed: %w", err)
	}
	items := make(map[int64]bool, len(ids))
	for _, id := range ids {
		items[id] = true
	}
	return items, nil
}

// EmbeddingLabel is a model label and the number of items embedded with it.
type EmbeddingLabel struct {
	Model string
	Items int
}

// ListEmbeddingLabels returns the model labels of a project's embeddings, the
// most used first.
func (s *Store) ListEmbeddingLabels(ctx context.Context, projectKey string) ([]EmbeddingLabel, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(embedding_model, ''), COUNT(DISTINCT item_id)
		FROM ops_memory.memory_chunks
		WHERE project_key = $1
		  AND embedding_json IS NOT NULL
		GROUP BY 1
		ORDER BY 2 DESC, 1
	`, projectKey)
	if err != nil {
		return nil, fmt.Errorf("list embedding labels: %w", err)
	}
	labels, err := pgx.CollectRows(rows, pgx.RowToStructByPos[EmbeddingLabel])
	if err != nil {
		return nil, fmt.Errorf("list embedding labels: %w", err)
	}
	return labels, nil
}

func (s *Store) syncBatch(ctx context.Context, projectKey string, embedder Embedder, options SyncOptions, afterID *int64, result *SyncResult) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, options.StepTimeout)
	defer cancel()

	chunks, err := s.listChunksToEmbed(ctx, projectKey, embedder.Name(), *afterID, options.BatchSize)
	if err != nil {
		return false, err
	}
	if len(chunks) == 0 {
		return true, nil
	}
	embedded, dimensions, err := s.EmbedChunks(ctx, projectKey, embedder, chunks)
	result.ChunksEmbedded += embedded
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return false, fmt.Errorf("batch of %d chunks took longer than %s, try a smaller batch size: %w", len(chunks), options.StepTimeout, err)
		}
		return false, err
	}
	result.Dimensions = dimensions
	*afterID = chunks[len(chunks)-1].ID
	return false, nil
}

// EmbedChunks embeds chunks in one call and stores the vectors. It returns how
// many it stored and the size of the vectors. A chunk that was replaced in the
// meantime is skipped.
func (s *Store) EmbedChunks(ctx context.Context, projectKey string, embedder Embedder, chunks []Chunk) (int, int, error) {
	if len(chunks) == 0 {
		return 0, 0, nil
	}
	texts := make([]string, 0, len(chunks))
	for _, chunk := range chunks {
		texts = append(texts, chunk.ChunkText)
	}
	vectors, err := embedder.Embed(ctx, texts, EmbeddingPassage)
	if err != nil {
		return 0, 0, err
	}

	metadata, err := json.Marshal(map[string]string{
		"embedded_by": embedder.Name(),
		"embedded_at": time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return 0, 0, fmt.Errorf("encode embedding metadata: %w", err)
	}
	stored := 0
	for index, chunk := range chunks {
		_, err := s.UpdateChunkEmbedding(ctx, projectKey, chunk.ID, vectors[index], embedder.Name(), metadata)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return stored, len(vectors[0]), err
		}
		stored++
	}
	return stored, len(vectors[0]), nil
}

func (s *Store) rechunkChangedItems(ctx context.Context, projectKey string, stepTimeout time.Duration, result *SyncResult) error {
	var afterID int64
	for {
		items, chunkTexts, err := s.listItemsWithChunkTexts(ctx, projectKey, afterID, stepTimeout)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return nil
		}
		for _, item := range items {
			if !sameChunkTexts(ChunkItem(item, DefaultChunkMaxChars), chunkTexts[item.ID]) {
				rechunked, err := s.rechunkItem(ctx, projectKey, item.ID, stepTimeout)
				if err != nil {
					return err
				}
				if rechunked {
					result.ItemsRechunked++
				}
			}
			result.ItemsChecked++
			afterID = item.ID
		}
	}
}

// rechunkItem locks an item and replaces its chunks, unless another run already
// did so or the item is gone. It reports whether it replaced them.
func (s *Store) rechunkItem(ctx context.Context, projectKey string, itemID int64, timeout time.Duration) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, fmt.Errorf("begin rechunk transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	item := Item{ID: itemID, ProjectKey: projectKey}
	err = tx.QueryRow(ctx, `
		SELECT item_type, title, COALESCE(summary, ''), body_md, COALESCE(platform, ''), COALESCE(area, '')
		FROM ops_memory.memory_items
		WHERE project_key = $1 AND id = $2
		FOR NO KEY UPDATE
	`, projectKey, itemID).Scan(&item.ItemType, &item.Title, &item.Summary, &item.BodyMD, &item.Platform, &item.Area)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock item to chunk: %w", err)
	}

	// A separate query, so it sees what another run committed while this one
	// waited for the lock.
	var texts []string
	if err := tx.QueryRow(ctx, `
		SELECT ARRAY(
			SELECT chunk_text
			FROM ops_memory.memory_chunks
			WHERE project_key = $1 AND item_id = $2
			ORDER BY chunk_index
		)
	`, projectKey, itemID).Scan(&texts); err != nil {
		return false, fmt.Errorf("read item chunks: %w", err)
	}
	chunks := ChunkItem(item, DefaultChunkMaxChars)
	if sameChunkTexts(chunks, texts) {
		return false, nil
	}

	if err := replaceChunks(ctx, tx, projectKey, itemID, chunks); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit rechunk transaction: %w", err)
	}
	return true, nil
}

func sameChunkTexts(chunks []CreateChunkInput, texts []string) bool {
	if len(chunks) != len(texts) {
		return false
	}
	for i, chunk := range chunks {
		if chunk.ChunkText != texts[i] {
			return false
		}
	}
	return true
}

// listItemsWithChunkTexts returns the next page of items by ID, with only the
// fields ChunkItem reads, and the stored chunk texts of each item in order.
func (s *Store) listItemsWithChunkTexts(ctx context.Context, projectKey string, afterID int64, timeout time.Duration) ([]Item, map[int64][]string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rows, err := s.pool.Query(ctx, `
		SELECT i.id, i.project_key, i.item_type, i.title, COALESCE(i.summary, ''), i.body_md,
			COALESCE(i.platform, ''), COALESCE(i.area, ''),
			ARRAY(
				SELECT c.chunk_text
				FROM ops_memory.memory_chunks c
				WHERE c.project_key = i.project_key AND c.item_id = i.id
				ORDER BY c.chunk_index
			)
		FROM ops_memory.memory_items i
		WHERE i.project_key = $1
		  AND i.id > $2
		ORDER BY i.id
		LIMIT $3
	`, projectKey, afterID, syncItemPageSize)
	if err != nil {
		return nil, nil, fmt.Errorf("list items to chunk: %w", err)
	}
	defer rows.Close()

	var items []Item
	chunkTexts := make(map[int64][]string)
	for rows.Next() {
		var item Item
		var texts []string
		if err := rows.Scan(&item.ID, &item.ProjectKey, &item.ItemType, &item.Title, &item.Summary,
			&item.BodyMD, &item.Platform, &item.Area, &texts); err != nil {
			return nil, nil, fmt.Errorf("scan item to chunk: %w", err)
		}
		items = append(items, item)
		chunkTexts[item.ID] = texts
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("iterate items to chunk: %w", err)
	}
	return items, chunkTexts, nil
}

func (s *Store) listChunksToEmbed(ctx context.Context, projectKey string, model string, afterID int64, limit int) ([]Chunk, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, chunk_text
		FROM ops_memory.memory_chunks
		WHERE project_key = $1
		  AND (embedding_json IS NULL OR embedding_model IS DISTINCT FROM $2)
		  AND id > $3
		ORDER BY id
		LIMIT $4
	`, projectKey, model, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("list chunks to embed: %w", err)
	}
	defer rows.Close()

	var chunks []Chunk
	for rows.Next() {
		var chunk Chunk
		if err := rows.Scan(&chunk.ID, &chunk.ChunkText); err != nil {
			return nil, fmt.Errorf("scan chunk to embed: %w", err)
		}
		chunks = append(chunks, chunk)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate chunks to embed: %w", err)
	}
	return chunks, nil
}
