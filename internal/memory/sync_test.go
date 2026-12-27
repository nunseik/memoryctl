package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// recordingEmbedder keeps the texts it was asked to embed. It can be slow, and
// can fail from a given call on.
type recordingEmbedder struct {
	model    string
	delay    time.Duration
	failFrom int
	batches  [][]string
}

func (e *recordingEmbedder) Name() string    { return e.model }
func (e *recordingEmbedder) Dimensions() int { return 2 }

func (e *recordingEmbedder) Embed(ctx context.Context, texts []string, _ EmbeddingPurpose) ([][]float32, error) {
	if e.failFrom > 0 && len(e.batches)+1 >= e.failFrom {
		return nil, errors.New("embedder down")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(e.delay):
	}
	e.batches = append(e.batches, texts)
	vectors := make([][]float32, len(texts))
	for i := range vectors {
		vectors[i] = []float32{1, 0}
	}
	return vectors, nil
}

func syncProject(t *testing.T, store *Store, project string, embedder Embedder, batchSize int) SyncResult {
	t.Helper()
	result, err := store.SyncEmbeddings(context.Background(), project, embedder, SyncOptions{BatchSize: batchSize, StepTimeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("sync embeddings: %v", err)
	}
	return result
}

// addTestItems inserts count notes, each short enough for one chunk.
func addTestItems(t *testing.T, store *Store, project string, count int) {
	t.Helper()
	if _, err := store.pool.Exec(context.Background(), `
		INSERT INTO ops_memory.memory_items (project_key, item_type, status, title)
		SELECT $1, 'note', 'open', 'Note ' || n FROM generate_series(1, $2::int) n
	`, project, count); err != nil {
		t.Fatalf("add items: %v", err)
	}
}

func TestSyncEmbeddingsOnlyWhatChanged(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	project := uniqueTestProject(t)
	long, err := store.CreateItem(ctx, CreateItemInput{
		ProjectKey: project, ItemType: "note", Title: "Limiter",
		BodyMD: strings.Repeat("Token bucket refill. ", 40) + "\n\n" + strings.Repeat("Redis holds the state. ", 40),
	})
	if err != nil {
		t.Fatal(err)
	}
	addTestItems(t, store, project, 2)
	addTestItems(t, store, project+"-other", 1)

	first := syncProject(t, store, project, &recordingEmbedder{model: "a"}, 32)
	if first.ItemsChecked != 3 || first.ItemsRechunked != 3 || first.ChunksEmbedded < 4 || first.Dimensions != 2 {
		t.Fatalf("first run: %+v, want 3 items, the long one with several chunks", first)
	}

	unchanged := &recordingEmbedder{model: "a"}
	if got := syncProject(t, store, project, unchanged, 32); got != (SyncResult{ItemsChecked: 3}) || len(unchanged.batches) != 0 {
		t.Errorf("second run: %+v with %d embedder calls, want nothing to do", got, len(unchanged.batches))
	}

	if _, err := store.UpdateItemStatus(ctx, project, long.ID, "resolved"); err != nil {
		t.Fatal(err)
	}
	if got := syncProject(t, store, project, &recordingEmbedder{model: "a"}, 32); got != (SyncResult{ItemsChecked: 3}) {
		t.Errorf("after a status change: %+v, want nothing to do", got)
	}

	// Now shorter, so the chunks left over from the old text must go too.
	if _, err := store.pool.Exec(ctx, `UPDATE ops_memory.memory_items SET body_md = 'Edited.' WHERE id = $1`, long.ID); err != nil {
		t.Fatal(err)
	}
	edited := &recordingEmbedder{model: "a"}
	if got := syncProject(t, store, project, edited, 32); got.ItemsRechunked != 1 || got.ChunksEmbedded != 1 {
		t.Errorf("after an edit: %+v, want one item with one chunk", got)
	}
	if len(edited.batches) != 1 || !strings.Contains(edited.batches[0][0], "Edited.") {
		t.Errorf("after an edit: embedded %q", edited.batches)
	}

	if got := syncProject(t, store, project, &recordingEmbedder{model: "b"}, 32); got.ItemsRechunked != 0 || got.ChunksEmbedded != 3 {
		t.Errorf("after switching models: %+v, want all 3 chunks embedded again", got)
	}
}

func TestSyncEmbeddingsCoversLargeProjectsAndResumes(t *testing.T) {
	store := openTestStore(t)
	project := uniqueTestProject(t)
	const items = syncItemPageSize*2 + 5
	addTestItems(t, store, project, items)

	failing := &recordingEmbedder{model: "a", failFrom: 3}
	stopped, err := store.SyncEmbeddings(context.Background(), project, failing, SyncOptions{BatchSize: 100, StepTimeout: 30 * time.Second})
	if err == nil || !strings.Contains(err.Error(), "embedder down") || stopped.ChunksEmbedded != 200 {
		t.Fatalf("failing run: %+v, %v, want 200 chunks stored before the error", stopped, err)
	}

	resumed := &recordingEmbedder{model: "a"}
	got := syncProject(t, store, project, resumed, 100)
	if got.ItemsChecked != items || got.ItemsRechunked != 0 || got.ChunksEmbedded != items-200 {
		t.Errorf("resumed run: %+v, want the remaining %d chunks", got, items-200)
	}
	for _, batch := range resumed.batches {
		if len(batch) > 100 {
			t.Errorf("batch of %d chunks, want at most 100", len(batch))
		}
	}
}

func TestSyncEmbeddingsTimeoutIsPerBatch(t *testing.T) {
	store := openTestStore(t)
	project := uniqueTestProject(t)
	addTestItems(t, store, project, 4)
	options := SyncOptions{BatchSize: 1, StepTimeout: time.Second}

	// Four batches of 300 ms take longer than the timeout together.
	got, err := store.SyncEmbeddings(context.Background(), project, &recordingEmbedder{model: "a", delay: 300 * time.Millisecond}, options)
	if err != nil || got.ChunksEmbedded != 4 {
		t.Fatalf("run longer than the timeout: %+v, %v", got, err)
	}

	// The shell's child keeps stdout open after the shell is killed.
	hanging, err := NewEmbedder("command", "sleep 10; echo", "b")
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	_, err = store.SyncEmbeddings(context.Background(), project, hanging, options)
	if err == nil || !strings.Contains(err.Error(), "smaller batch size") {
		t.Errorf("hanging batch: %v, want a timeout error", err)
	}
	if elapsed := time.Since(started); elapsed > 6*time.Second {
		t.Errorf("hanging batch stopped after %s, want about the 1s timeout", elapsed)
	}
}

func TestSyncEmbeddingsReportsProgress(t *testing.T) {
	store := openTestStore(t)
	project := uniqueTestProject(t)
	addTestItems(t, store, project, 5)
	var progress []int
	_, err := store.SyncEmbeddings(context.Background(), project, &recordingEmbedder{model: "a"}, SyncOptions{
		BatchSize: 2, StepTimeout: 30 * time.Second, Progress: func(n int) { progress = append(progress, n) },
	})
	if err != nil || fmt.Sprint(progress) != "[2 4 5]" {
		t.Errorf("progress %v, %v, want [2 4 5]", progress, err)
	}
}

func TestSyncEmbeddingsConcurrentRuns(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	project := uniqueTestProject(t)
	const items = 20
	addTestItems(t, store, project, items)

	// The first round chunks new items, the others chunk edited ones.
	for round := 0; round < 5; round++ {
		start := make(chan struct{})
		type outcome struct {
			result SyncResult
			err    error
		}
		outcomes := make(chan outcome, 2)
		for range 2 {
			go func() {
				<-start
				result, err := store.SyncEmbeddings(ctx, project, &recordingEmbedder{model: "a"}, SyncOptions{BatchSize: 32, StepTimeout: 30 * time.Second})
				outcomes <- outcome{result, err}
			}()
		}
		close(start)
		rechunked := 0
		for range 2 {
			got := <-outcomes
			if got.err != nil {
				t.Errorf("round %d: %v", round, got.err)
			}
			rechunked += got.result.ItemsRechunked
		}
		// A run that waited for the other one must not replace its chunks again:
		// that would drop embeddings the other run has just stored.
		if rechunked != items {
			t.Errorf("round %d: items chunked %d times, want each of the %d once", round, rechunked, items)
		}
		if got := syncProject(t, store, project, &recordingEmbedder{model: "a"}, 32); got != (SyncResult{ItemsChecked: items}) {
			t.Errorf("round %d: a later run did %+v, want nothing to do", round, got)
		}
		if _, err := store.pool.Exec(ctx, `UPDATE ops_memory.memory_items SET body_md = 'Round ' || $2::text WHERE project_key = $1`, project, fmt.Sprint(round)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCountItemsToSync(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	project := uniqueTestProject(t)
	check := func(step, model string, want int) {
		t.Helper()
		got, err := store.CountItemsToSync(ctx, project, model, 30*time.Second)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if got != want {
			t.Errorf("%s: got %d, want %d", step, got, want)
		}
	}

	check("no items", "a", 0)
	addTestItems(t, store, project+"-other", 1)
	const items = syncItemPageSize + 5
	addTestItems(t, store, project, items)
	check("never synced", "a", items)
	syncProject(t, store, project, &recordingEmbedder{model: "a"}, 100)
	check("synced", "a", 0)
	check("another model", "b", items)

	// The first and the last item, so on different pages.
	if _, err := store.pool.Exec(ctx, `
		UPDATE ops_memory.memory_items SET body_md = 'Edited.'
		WHERE id IN (SELECT MIN(id) FROM ops_memory.memory_items WHERE project_key = $1
			UNION SELECT MAX(id) FROM ops_memory.memory_items WHERE project_key = $1)
	`, project); err != nil {
		t.Fatal(err)
	}
	check("two edited", "a", 2)
	check("two edited, another model", "b", items) // each item counts once

	if _, err := store.pool.Exec(ctx, `
		UPDATE ops_memory.memory_chunks SET embedding_json = NULL
		WHERE item_id = (SELECT MIN(id) + 1 FROM ops_memory.memory_items WHERE project_key = $1)
	`, project); err != nil {
		t.Fatal(err)
	}
	check("two edited, one chunk not embedded", "a", 3)

	syncProject(t, store, project, &recordingEmbedder{model: "a"}, 100)
	check("synced again", "a", 0)
	labels, err := store.ListEmbeddingLabels(ctx, project)
	if err != nil || len(labels) != 1 || labels[0] != (EmbeddingLabel{Model: "a", Items: items}) {
		t.Errorf("labels: %+v, %v", labels, err)
	}
}

func TestSyncEmbeddingsKeepOtherModels(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	project := uniqueTestProject(t)
	addTestItems(t, store, project, 2)
	sync := func(embedder *recordingEmbedder) (SyncResult, error) {
		return store.SyncEmbeddings(ctx, project, embedder, SyncOptions{BatchSize: 32, StepTimeout: 30 * time.Second, KeepOtherModels: true})
	}
	if got, err := sync(&recordingEmbedder{model: "a"}); err != nil || got.ChunksEmbedded != 2 {
		t.Fatalf("no embeddings yet: %+v, %v", got, err)
	}

	// An outdated item must keep its old embedding too.
	if _, err := store.pool.Exec(ctx, `UPDATE ops_memory.memory_items SET body_md = 'Edited.' WHERE project_key = $1`, project); err != nil {
		t.Fatal(err)
	}
	other := &recordingEmbedder{model: "b"}
	if got, err := sync(other); !errors.Is(err, ErrOtherModelEmbeddings) || got != (SyncResult{}) || len(other.batches) != 0 {
		t.Errorf("another model: %+v, %v, %d batches", got, err, len(other.batches))
	}
	if labels, err := store.ListEmbeddingLabels(ctx, project); err != nil || len(labels) != 1 || labels[0] != (EmbeddingLabel{"a", 2}) {
		t.Errorf("labels after another model: %+v, %v", labels, err)
	}
	if got, err := sync(&recordingEmbedder{model: "a"}); err != nil || got.ItemsRechunked != 2 || got.ChunksEmbedded != 2 {
		t.Errorf("the same model: %+v, %v", got, err)
	}
}

func TestTryLockSync(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	project := uniqueTestProject(t)
	lock := func(key string, want bool) func() {
		t.Helper()
		release, locked, err := store.TryLockSync(ctx, key)
		if err != nil || locked != want {
			t.Fatalf("lock %s: %v, %v, want %v", key, locked, err, want)
		}
		return release
	}
	release := lock(project, true)
	lock(project, false)
	lock(project+"-other", true)()
	release()
	lock(project, true)() // free at once after release
}
