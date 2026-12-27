package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	projectmemory "github.com/nunseik/memoryctl/internal/memory"
)

func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if condition() {
			return
		}
	}
	t.Fatalf("timed out waiting until %s", what)
}

// loggingEmbedder returns a command that answers for any number of texts, and a
// function that returns the titles of the items it embedded as passages. Each
// title must be one word.
func loggingEmbedder(t *testing.T) (string, func() []string) {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "embed.sh")
	logFile := filepath.Join(dir, "log")
	writeFile(t, script, `input=$(cat)
titles=$(printf '%s' "$input" | grep -o 'Item[0-9]*')
case "$input" in *'"purpose":"passage"'*) printf '%s\n' "$titles" >> "$1" ;; esac
count=$(printf '%s' "$input" | grep -o 'Item[0-9]*' | wc -l)
printf '{"vectors":[[1,0]'
i=1; while [ $i -lt $count ]; do printf ',[1,0]'; i=$((i+1)); done
printf ']}'
`)
	return "sh '" + script + "' '" + logFile + "'", func() []string {
		content, err := os.ReadFile(logFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		return strings.Fields(string(content))
	}
}

func (c mcpClient) finds(query string, id int64) bool {
	c.t.Helper()
	text, isError := c.call("semantic_search", map[string]any{"query": query, "limit": 100})
	if isError {
		return false
	}
	var hits []semanticHitSummary
	decodeJSON(c.t, text, &hits)
	return slices.ContainsFunc(hits, func(hit semanticHitSummary) bool { return hit.ID == id })
}

func TestIntegrationMCPEmbedsInBackground(t *testing.T) {
	db := requireDB(t)
	project := uniqueProject(t)
	command, embedded := loggingEmbedder(t)
	db.env = append(db.env, "MEMORY_EMBEDDING_COMMAND="+command)
	old := db.create("note", "--project", project, "--title", "Item1")

	readOnly := db.startMCP(project, "--embedding-model", "fake", "--read-only")
	readOnly.ok("context", nil)
	spare := db.startMCP(project, "--embedding-model", "fake")
	spare.toolNames()
	time.Sleep(time.Second)
	if got := embedded(); len(got) != 0 {
		t.Fatalf("a read-only and an unused server embedded %v", got)
	}

	// The first call embeds what was there, and record adds to it.
	client := db.startMCP(project, "--embedding-model", "fake")
	client.ok("context", nil)
	waitFor(t, "the old item is found", func() bool { return client.finds("Item", old.ID) })
	var created itemJSON
	decodeJSON(t, client.ok("record", map[string]any{"type": "note", "title": "Item2"}), &created)
	waitFor(t, "the new item is found", func() bool { return client.finds("Item", created.ID) })
	if got := embedded(); !slices.Equal(got, []string{"Item1", "Item2"}) {
		t.Errorf("embedded %v, want each item once", got)
	}
}

func TestIntegrationMCPServersEmbedOnce(t *testing.T) {
	db := requireDB(t)
	project := uniqueProject(t)
	command, embedded := loggingEmbedder(t)
	db.env = append(db.env, "MEMORY_EMBEDDING_COMMAND="+command)

	servers := []mcpClient{
		db.startMCP(project, "--embedding-model", "fake"),
		db.startMCP(project, "--embedding-model", "fake"),
	}
	const items = 20
	ids := make([]int64, items)
	for i := range items {
		var created itemJSON
		decodeJSON(t, servers[i%2].ok("record", map[string]any{"type": "note", "title": fmt.Sprintf("Item%d", 100+i)}), &created)
		ids[i] = created.ID
	}
	waitFor(t, "every item is embedded", func() bool { return len(embedded()) >= items })
	for _, id := range ids {
		waitFor(t, "every item is found", func() bool { return servers[0].finds("Item", id) })
	}
	time.Sleep(time.Second)
	got := embedded()
	slices.Sort(got)
	if len(got) != items || len(slices.Compact(got)) != items {
		t.Errorf("embedded %v, want each of the %d items once", got, items)
	}
}

func TestIntegrationMCPKeepsOtherModels(t *testing.T) {
	db := requireDB(t)
	project := uniqueProject(t)
	command, embedded := loggingEmbedder(t)
	db.env = append(db.env, "MEMORY_EMBEDDING_COMMAND="+command)
	db.create("note", "--project", project, "--title", "Item1")
	db.ok("embed-sync", "--project", project, "--all", "--provider", "hash", "--model", "original")

	client := db.startMCP(project, "--embedding-model", "fake")
	client.ok("record", map[string]any{"type": "note", "title": "Item2"})
	time.Sleep(1500 * time.Millisecond)
	if got := embedded(); len(got) != 0 {
		t.Errorf("embedded %v, want nothing", got)
	}
	result := db.doctor(nil, "--project", project)
	checkDoctorLine(t, result, "embeddings", "ok", `labels in use: "original" (1 item);`)

	// After switching on purpose, the running server continues with the new label.
	db.ok("embed-sync", "--project", project, "--all", "--provider", "command", "--model", "fake")
	var created itemJSON
	decodeJSON(t, client.ok("record", map[string]any{"type": "note", "title": "Item3"}), &created)
	waitFor(t, "the new item is found", func() bool { return client.finds("Item", created.ID) })
}

func TestIntegrationMCPRecordsWithEmbedderDown(t *testing.T) {
	db := requireDB(t)
	project := uniqueProject(t)
	db.env = append(db.env, "MEMORY_EMBEDDING_COMMAND=sleep 60")
	client := db.startMCP(project, "--embedding-model", "fake")
	client.ok("context", nil)
	time.Sleep(700 * time.Millisecond) // the embedder has nothing to do yet
	started := time.Now()
	for i := range 3 {
		client.ok("record", map[string]any{"type": "note", "title": fmt.Sprintf("Item%d", i)})
		time.Sleep(200 * time.Millisecond)
	}
	client.ok("search", map[string]any{"query": "Item1"})
	// startMCP's cleanup checks that the server stops cleanly during a sync.
	if err := client.session.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("record, search and shutdown took %s with a hanging embedder", elapsed)
	}
}

func TestIntegrationEmbedSyncWaitsForLock(t *testing.T) {
	db := requireDB(t)
	project := uniqueProject(t)
	db.create("note", "--project", project, "--title", "Item1")
	store := openStoreForTest(t, db)
	release, locked, err := store.TryLockSync(context.Background(), project)
	if err != nil || !locked {
		t.Fatalf("lock: %v, %v", locked, err)
	}

	cmd := cliCommand(t, db.env, "embed-sync", "--project", project, "--all", "--provider", "hash")
	var stderr lockedBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "embed-sync says that it waits", func() bool { return strings.Contains(stderr.String(), "waiting for it to finish") })
	time.Sleep(1200 * time.Millisecond) // past its next attempt
	if labels, err := store.ListEmbeddingLabels(context.Background(), project); err != nil || len(labels) != 0 {
		t.Errorf("embedded while another sync held the lock: %v, %v", labels, err)
	}
	release()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("embed-sync: %v\n%s", err, stderr.String())
	}
	if got := strings.Count(stderr.String(), "waiting for it"); got != 1 {
		t.Errorf("said %d times that it waits, want once", got)
	}
	if labels, err := store.ListEmbeddingLabels(context.Background(), project); err != nil || len(labels) != 1 {
		t.Errorf("after the lock was released: %v, %v", labels, err)
	}
}

type lockedBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

func openStoreForTest(t *testing.T, db testDB) *projectmemory.Store {
	t.Helper()
	store, err := projectmemory.NewStore(context.Background(), projectmemory.Config{DatabaseURL: strings.TrimPrefix(db.env[0], "MEMORY_DATABASE_URL=")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	return store
}

// flakyEmbedder fails until it is fixed.
type flakyEmbedder struct {
	mu    sync.Mutex
	fixed bool
	calls int
}

func (e *flakyEmbedder) Name() string    { return "flaky" }
func (e *flakyEmbedder) Dimensions() int { return 1 }

func (e *flakyEmbedder) Embed(_ context.Context, texts []string, _ projectmemory.EmbeddingPurpose) ([][]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls++
	if !e.fixed {
		return nil, errors.New("embedder down")
	}
	vectors := make([][]float32, len(texts))
	for i := range vectors {
		vectors[i] = []float32{1}
	}
	return vectors, nil
}

func (e *flakyEmbedder) fix() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.fixed = true
}

func (e *flakyEmbedder) callCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

// startBackgroundSync runs a worker with short delays and returns its log.
func startBackgroundSync(t *testing.T, store *projectmemory.Store, project string, embedder projectmemory.Embedder, options ...func(*backgroundSync)) (*backgroundSync, *lockedBuffer) {
	t.Helper()
	logged := &lockedBuffer{}
	background := newBackgroundSync(store, project, embedder)
	background.logf = func(format string, args ...any) { fmt.Fprintf(logged, format+"\n", args...) }
	background.settle = 10 * time.Millisecond
	background.busyDelay, background.maxBusyDelay = 20*time.Millisecond, 50*time.Millisecond
	background.failDelay, background.maxFailDelay = 20*time.Millisecond, 200*time.Millisecond
	for _, option := range options {
		option(background)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		background.run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return background, logged
}

func TestIntegrationBackgroundSyncRetries(t *testing.T) {
	db := requireDB(t)
	project := uniqueProject(t)
	db.create("note", "--project", project, "--title", "Item1")
	store := openStoreForTest(t, db)
	isEmbedded := func() bool {
		labels, err := store.ListEmbeddingLabels(context.Background(), project)
		if err != nil {
			t.Fatal(err)
		}
		return len(labels) == 1 && labels[0].Items == 1
	}
	release, locked, err := store.TryLockSync(context.Background(), project)
	if err != nil || !locked {
		t.Fatalf("lock: %v, %v", locked, err)
	}

	embedder := &flakyEmbedder{}
	background, logged := startBackgroundSync(t, store, project, embedder)
	background.signal()
	time.Sleep(300 * time.Millisecond)
	if calls := embedder.callCount(); calls != 0 {
		t.Errorf("%d embedder calls while another process held the lock", calls)
	}
	release()
	waitFor(t, "it tries several times", func() bool { return embedder.callCount() >= 4 })
	if got := strings.Count(logged.String(), "embedder down"); got != 1 {
		t.Errorf("logged the same problem %d times, want once:\n%s", got, logged)
	}
	embedder.fix()
	waitFor(t, "the item is embedded", isEmbedded)
}

// After a long outage, a new item must not wait for the next scheduled attempt.
func TestIntegrationBackgroundSyncSignalEndsLongWait(t *testing.T) {
	db := requireDB(t)
	project := uniqueProject(t)
	db.create("note", "--project", project, "--title", "Item1")
	embedder := &flakyEmbedder{}
	background, _ := startBackgroundSync(t, openStoreForTest(t, db), project, embedder, func(b *backgroundSync) {
		b.failDelay, b.maxFailDelay = 300*time.Millisecond, time.Hour
	})
	background.signal()
	// The waits double: after the fifth failure, the next one is 4.8 s.
	waitFor(t, "the first attempt fails", func() bool { return embedder.callCount() == 1 })

	// Frequent signals do not hammer an embedder that is down.
	started := time.Now()
	for time.Since(started) < time.Second {
		background.signal()
		time.Sleep(5 * time.Millisecond)
	}
	if calls := embedder.callCount(); calls < 3 || calls > 5 {
		t.Errorf("%d attempts in about 1 s of signals, want one per 300 ms", calls)
	}

	waitFor(t, "the fifth attempt fails", func() bool { return embedder.callCount() >= 5 })
	time.Sleep(400 * time.Millisecond) // past the shortest wait
	calls := embedder.callCount()
	embedder.fix()
	background.signal()
	started = time.Now()
	waitFor(t, "it tries again", func() bool { return embedder.callCount() > calls })
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Errorf("tried again %s after the signal, want at once", elapsed)
	}
}

func TestIntegrationBackgroundSyncExplainsOtherModel(t *testing.T) {
	db := requireDB(t)
	project := uniqueProject(t)
	db.create("note", "--project", project, "--title", "Item1")
	db.ok("embed-sync", "--project", project, "--all", "--provider", "hash", "--model", "original")
	embedder := &flakyEmbedder{fixed: true}
	background, logged := startBackgroundSync(t, openStoreForTest(t, db), project, embedder)
	background.signal()
	waitFor(t, "the reason is logged", func() bool {
		return strings.Contains(logged.String(), `"original", not "flaky"; nothing was changed`)
	})
	time.Sleep(200 * time.Millisecond)
	if calls := embedder.callCount(); calls != 0 {
		t.Errorf("%d embedder calls, want none", calls)
	}
}

func TestBackgroundSyncSignals(t *testing.T) {
	background := newBackgroundSync(nil, "demo", nil)
	signaled := func() bool {
		select {
		case <-background.wake:
			return true
		default:
			return false
		}
	}
	handler := background.middleware(func(context.Context, string, mcp.Request) (mcp.Result, error) { return nil, nil })
	call := func(method, tool string) {
		_, _ = handler(context.Background(), method, &mcp.ServerRequest[*mcp.CallToolParamsRaw]{Params: &mcp.CallToolParamsRaw{Name: tool}})
	}
	for i, step := range []struct {
		method, tool string
		want         bool
	}{
		{"tools/list", "", false},
		{"tools/call", "context", true}, // the first call
		{"tools/call", "search", false},
		{"tools/call", "record", true},
		{"tools/call", "set_status", false},
	} {
		call(step.method, step.tool)
		if got := signaled(); got != step.want {
			t.Errorf("step %d, %s %s: signaled %v, want %v", i, step.method, step.tool, got, step.want)
		}
	}
	// Signals nobody has handled yet count as one, and never block.
	call("tools/call", "record")
	call("tools/call", "record")
	if !signaled() || signaled() {
		t.Error("two signals: want one run")
	}
}
