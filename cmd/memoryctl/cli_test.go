package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The tests run the real CLI: the test binary re-executes itself with
// MEMORYCTL_TEST_RUN_MAIN=1, which makes TestMain call main() instead of the
// tests. That covers flag parsing, exit codes and stdout/stderr as users see them.
//
// Tests that need PostgreSQL run only when MEMORYCTL_TEST_DATABASE_URL is set,
// for example:
//
//	docker compose up -d
//	MEMORYCTL_TEST_DATABASE_URL=postgres://memory:memory@localhost:5433/memory go test ./...
//
// Each test uses its own project key, so they can share a database and run in
// parallel. Please start new tests with t.Parallel(): with -race, every run of
// the CLI takes at least a second, because Go waits before the process exits.
// Tests that depend on timing, such as those in background_sync_test.go, do not
// call it; Go runs them before the parallel ones.

func TestMain(m *testing.M) {
	if os.Getenv("MEMORYCTL_TEST_RUN_MAIN") == "1" {
		var args []string
		if err := json.Unmarshal([]byte(os.Getenv("MEMORYCTL_TEST_ARGS")), &args); err != nil {
			panic(err)
		}
		os.Args = append([]string{"memoryctl"}, args...)
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type cliResult struct {
	stdout   string
	stderr   string
	exitCode int
}

func cliCommand(t *testing.T, env []string, args ...string) *exec.Cmd {
	t.Helper()
	encodedArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(cleanEnv(),
		"MEMORYCTL_TEST_RUN_MAIN=1",
		"MEMORYCTL_TEST_ARGS="+string(encodedArgs),
	)
	cmd.Env = append(cmd.Env, env...)
	return cmd
}

func runCLI(t *testing.T, env []string, args ...string) cliResult {
	t.Helper()
	cmd := cliCommand(t, env, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := cliResult{stdout: stdout.String(), stderr: stderr.String()}
	var exitErr *exec.ExitError
	switch {
	case errors.As(err, &exitErr):
		result.exitCode = exitErr.ExitCode()
	case err != nil:
		t.Fatalf("run memoryctl %v: %v", args, err)
	}
	return result
}

// cleanEnv drops the memoryctl variables of the developer's shell, so tests
// never touch a real store by accident.
func cleanEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "MEMORY_") || strings.HasPrefix(entry, "MEMORYCTL_TEST_RUN_MAIN=") || strings.HasPrefix(entry, "MEMORYCTL_TEST_ARGS=") {
			continue
		}
		env = append(env, entry)
	}
	return env
}

func TestCLIUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"help"}, {"--help"}} {
		result := runCLI(t, nil, args...)
		if result.exitCode != 0 || !strings.Contains(result.stderr, "Usage:") || !strings.Contains(result.stderr, "memoryctl mcp --project") {
			t.Errorf("%v: exit %d, stderr %q", args, result.exitCode, result.stderr)
		}
	}

	result := runCLI(t, nil, "version")
	if result.exitCode != 0 || !strings.HasPrefix(result.stdout, "memoryctl ") {
		t.Errorf("version: exit %d, stdout %q", result.exitCode, result.stdout)
	}

	result = runCLI(t, nil)
	if result.exitCode != 2 || !strings.Contains(result.stderr, "Usage:") {
		t.Errorf("no args: exit %d, stderr %q", result.exitCode, result.stderr)
	}

	result = runCLI(t, nil, "frobnicate")
	if result.exitCode != 2 || !strings.Contains(result.stderr, `unknown command "frobnicate"`) {
		t.Errorf("unknown command: exit %d, stderr %q", result.exitCode, result.stderr)
	}
}

func TestCLIRequiresDatabaseURL(t *testing.T) {
	t.Parallel()
	result := runCLI(t, nil, "context", "--project", "demo")
	if result.exitCode != 1 || !strings.Contains(result.stderr, "pass --db or set MEMORY_DATABASE_URL") {
		t.Fatalf("exit %d, stderr %q", result.exitCode, result.stderr)
	}

	// DATABASE_URL is deliberately ignored.
	result = runCLI(t, []string{"DATABASE_URL=postgres://app@localhost/app"}, "context", "--project", "demo")
	if result.exitCode != 1 || !strings.Contains(result.stderr, "pass --db or set MEMORY_DATABASE_URL") {
		t.Fatalf("with DATABASE_URL: exit %d, stderr %q", result.exitCode, result.stderr)
	}
}

func TestCLIValidatesFlagsBeforeConnecting(t *testing.T) {
	t.Parallel()
	// No database is configured, so each of these must fail on its own
	// validation, not on the connection.
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"decision", "--project", "demo"}, "decision requires --project and --title"},
		{[]string{"add", "--project", "demo", "--title", "x"}, "add requires --project, --type, and --title"},
		{[]string{"add", "--project", "demo", "--type", "decision", "--title", "x", "--supersedes", "-1"}, "--supersedes must be a positive item id"},
		{[]string{"search", "--project", "demo"}, "search requires --project and --query"},
		{[]string{"search", "--project", "demo", "--query", "x", "--format", "yaml"}, `--format "yaml" is not one of json, text`},
		{[]string{"semantic-search", "--project", "demo", "--query", "x", "--format", ""}, `--format "" is not one of json, text`},
		{[]string{"context", "--project", "demo", "--format", "TEXT"}, `--format "TEXT" is not one of json, text`},
		{[]string{"list", "--project", "demo", "--format", "yaml"}, `--format "yaml" is not one of json, text`},
		{[]string{"checkpoints", "--project", "demo", "--format", "yaml"}, `--format "yaml" is not one of json, text`},
		{[]string{"context", "--project", "demo", "--format", "text", "--full"}, "--full cannot be combined with --format text"},
		{[]string{"mcp"}, "mcp requires --project"},
		{[]string{"mcp", "--project", "demo", "--embedding-model", "e5"}, "requires MEMORY_EMBEDDING_COMMAND"},
		{[]string{"status", "--project", "demo", "--id", "1"}, "status requires --project, --id, and --status"},
		{[]string{"show", "--project", "demo"}, "show requires --project and --id"},
		{[]string{"embed-sync", "--project", "demo", "--all"}, "requires --provider"},
		{[]string{"embed-sync", "--project", "demo", "--all", "--provider", "command", "--command", "cat"}, "requires --model"},
		{[]string{"embed-sync", "--project", "demo", "--all", "--provider", "hash", "--limit", "5"}, "cannot be combined with --limit"},
		{[]string{"embed-sync", "--project", "demo", "--all", "--provider", "hash", "--missing-only=false"}, "cannot be combined with --missing-only"},
		{[]string{"embed-sync", "--project", "demo", "--all", "--provider", "hash", "--batch-size", "0"}, "--batch-size must be positive"},
		{[]string{"embed-sync", "--project", "demo", "--batch-size", "5"}, "--batch-size requires --all"},
		{[]string{"rename-project", "--from", "a", "--to", "b"}, "rerun with --yes"},
		{[]string{"rename-project", "--from", "a", "--to", "a", "--yes"}, "different --from and --to"},
		{[]string{"checkpoint", "--project", "demo", "--title", "x", "--metadata", "{"}, "invalid --metadata"},
		{[]string{"decision", "--project", "demo", "--title", "x", "--bogus"}, "flag provided but not defined: -bogus"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			t.Parallel()
			result := runCLI(t, nil, tc.args...)
			if result.exitCode == 0 || !strings.Contains(result.stderr, tc.want) {
				t.Errorf("exit %d, stderr %q, want it to contain %q", result.exitCode, result.stderr, tc.want)
			}
		})
	}
}

func TestCLIImportHandoffDryRunNeedsNoDatabase(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	handoff := filepath.Join(dir, "HANDOFF.md")
	writeFile(t, handoff, "# Handoff\n\nWhere we are.\n\n## Decisions\n\nUse a token bucket.\n\n## Risks\n\nRedis is shared.\n")
	rules := filepath.Join(dir, "rules.json")
	writeFile(t, rules, `{"sections":[{"match":["risk"],"type":"issue","status":"watching"}],"content":[{"match":["redis"],"tags":["redis"]}]}`)

	result := runCLI(t, nil, "import-handoff", "--project", "demo", "--file", handoff, "--rules", rules, "--dry-run")
	if result.exitCode != 0 {
		t.Fatalf("exit %d, stderr %q", result.exitCode, result.stderr)
	}
	var preview struct {
		Checkpoint struct{ ItemType, Title string } `json:"checkpoint"`
		Items      []struct {
			Title    string   `json:"title"`
			ItemType string   `json:"item_type"`
			Status   string   `json:"status"`
			Tags     []string `json:"tags"`
		} `json:"items"`
	}
	decodeJSON(t, result.stdout, &preview)
	if preview.Checkpoint.Title != "Import handoff: Handoff" {
		t.Errorf("checkpoint title %q", preview.Checkpoint.Title)
	}
	// The rules file replaces the built-in rules, so "Decisions" is a note.
	if len(preview.Items) != 2 ||
		preview.Items[0].ItemType != "note" ||
		preview.Items[1].ItemType != "issue" || preview.Items[1].Status != "watching" ||
		!strings.Contains(strings.Join(preview.Items[1].Tags, ","), "redis") {
		t.Errorf("unexpected items: %+v", preview.Items)
	}

	writeFile(t, rules, `{"sections":[{"match":["risk"],"type":"epic","status":"open"}]}`)
	result = runCLI(t, nil, "import-handoff", "--project", "demo", "--file", handoff, "--rules", rules, "--dry-run")
	if result.exitCode == 0 || !strings.Contains(result.stderr, `type "epic"`) {
		t.Errorf("invalid rules: exit %d, stderr %q", result.exitCode, result.stderr)
	}
}

// --- PostgreSQL integration -------------------------------------------------

type testDB struct {
	t   *testing.T
	env []string
}

var (
	initOnce   sync.Once
	initResult = cliResult{exitCode: -1}
)

// requireDB returns the shared test database. It creates the schema only once:
// init changes tables and triggers, which could disturb tests running in parallel.
func requireDB(t *testing.T) testDB {
	t.Helper()
	url := os.Getenv("MEMORYCTL_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set MEMORYCTL_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	db := testDB{t: t, env: []string{"MEMORY_DATABASE_URL=" + url}}
	initOnce.Do(func() { initResult = runCLI(t, db.env, "init") })
	if initResult.exitCode != 0 {
		t.Fatalf("memoryctl init: exit %d\nstderr: %s", initResult.exitCode, initResult.stderr)
	}
	return db
}

func (db testDB) ok(args ...string) string {
	db.t.Helper()
	result := runCLI(db.t, db.env, args...)
	if result.exitCode != 0 {
		db.t.Fatalf("memoryctl %v: exit %d\nstderr: %s", args, result.exitCode, result.stderr)
	}
	return result.stdout
}

type itemJSON struct {
	ID           int64    `json:"id"`
	ProjectKey   string   `json:"project_key"`
	ItemType     string   `json:"item_type"`
	Status       string   `json:"status"`
	Title        string   `json:"title"`
	Tags         []string `json:"tags"`
	SupersedesID *int64   `json:"supersedes_item_id,omitempty"`
}

func (db testDB) create(kind string, args ...string) itemJSON {
	db.t.Helper()
	var item itemJSON
	decodeJSON(db.t, db.ok(append([]string{kind}, args...)...), &item)
	if item.ID == 0 {
		db.t.Fatalf("%s returned no id", kind)
	}
	return item
}

func uniqueProject(t *testing.T) string {
	return fmt.Sprintf("test-%s-%d", strings.ToLower(t.Name()), time.Now().UnixNano())
}

// Not parallel: see requireDB.
func TestIntegrationInitIsIdempotent(t *testing.T) {
	db := requireDB(t)
	if out := db.ok("init"); strings.TrimSpace(out) != "schema initialized" {
		t.Fatalf("second init: %q", out)
	}
}

func TestIntegrationDBFlagOverridesEnv(t *testing.T) {
	t.Parallel()
	url := os.Getenv("MEMORYCTL_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set MEMORYCTL_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	env := []string{"MEMORY_DATABASE_URL=postgres://nobody@127.0.0.1:1/none?connect_timeout=2"}
	result := runCLI(t, env, "checkpoints", "--project", uniqueProject(t), "--db", url)
	if result.exitCode != 0 {
		t.Fatalf("--db should win over MEMORY_DATABASE_URL: exit %d, stderr %q", result.exitCode, result.stderr)
	}
}

func TestIntegrationContextWorkflow(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)
	p := []string{"--project", project}

	checkpoint := db.create("checkpoint", append(p, "--title", "Rate limiter: token bucket in place")...)
	decision := db.create("decision", append(p, "--title", "Use a token bucket per API key", "--body", "Fixed windows burst at edges.")...)
	blocker := db.create("blocker", append(p, "--title", "Staging Redis is shared")...)
	task := db.create("task", append(p, "--title", "Add a 429 test for the bulk endpoint")...)
	otherDecision := db.create("decision", append(p, "--title", "Structured JSON logs")...)
	note := db.create("note", append(p, "--title", "Load test of the token bucket refill rate")...)

	if checkpoint.ItemType != "checkpoint" || checkpoint.Status != "active" ||
		decision.Status != "verified" || blocker.Status != "blocked" || task.Status != "open" {
		t.Fatalf("unexpected defaults: %+v %+v %+v %+v", checkpoint, decision, blocker, task)
	}

	var ctxOut struct {
		Mode             string     `json:"mode"`
		LatestCheckpoint *itemJSON  `json:"latest_checkpoint"`
		OpenBlockers     []itemJSON `json:"open_blockers"`
		RecentDecisions  []itemJSON `json:"recent_decisions"`
		ActiveTasks      []itemJSON `json:"active_tasks"`
		RelevantHits     []itemJSON `json:"relevant_hits"`
	}
	decodeJSON(t, db.ok("context", "--project", project, "--query", "token bucket"), &ctxOut)
	if ctxOut.Mode != "compact" || ctxOut.LatestCheckpoint == nil || ctxOut.LatestCheckpoint.ID != checkpoint.ID {
		t.Fatalf("context checkpoint: %+v", ctxOut)
	}
	if !hasID(ctxOut.OpenBlockers, blocker.ID) || !hasID(ctxOut.RecentDecisions, decision.ID) || !hasID(ctxOut.ActiveTasks, task.ID) {
		t.Fatalf("context lists: %+v", ctxOut)
	}
	// A query narrows the typed lists to matching items and puts other
	// matches in relevant_hits.
	if hasID(ctxOut.RecentDecisions, otherDecision.ID) {
		t.Errorf("decision not matching the query is listed: %+v", ctxOut.RecentDecisions)
	}
	if !hasID(ctxOut.RelevantHits, note.ID) || hasID(ctxOut.RelevantHits, decision.ID) {
		t.Errorf("relevant_hits should hold the note and not repeat the decision: %+v", ctxOut.RelevantHits)
	}

	var hits []itemJSON
	decodeJSON(t, db.ok(append([]string{"search"}, append(p, "--query", "token bucket")...)...), &hits)
	if !hasID(hits, decision.ID) || !hasID(hits, note.ID) || hasID(hits, otherDecision.ID) {
		t.Errorf("search: %+v", hits)
	}

	// Resolving the blocker removes it from context.
	db.ok(append([]string{"status"}, append(p, "--id", fmt.Sprint(blocker.ID), "--status", "resolved")...)...)
	decodeJSON(t, db.ok(append([]string{"context"}, p...)...), &ctxOut)
	if hasID(ctxOut.OpenBlockers, blocker.ID) {
		t.Errorf("resolved blocker still in context: %+v", ctxOut.OpenBlockers)
	}

	// Links and refs are accepted and returned.
	var link struct {
		LinkType string `json:"link_type"`
	}
	decodeJSON(t, db.ok(append([]string{"link"}, append(p, "--from", fmt.Sprint(task.ID), "--to", fmt.Sprint(decision.ID), "--type", "implements")...)...), &link)
	if link.LinkType != "implements" {
		t.Errorf("link: %+v", link)
	}
	var ref struct {
		RefKind  string `json:"ref_kind"`
		RepoPath string `json:"repo_path"`
	}
	decodeJSON(t, db.ok(append([]string{"ref"}, append(p, "--item", fmt.Sprint(decision.ID), "--kind", "file", "--path", "internal/ratelimit/bucket.go")...)...), &ref)
	if ref.RefKind != "file" || ref.RepoPath != "internal/ratelimit/bucket.go" {
		t.Errorf("ref: %+v", ref)
	}

	// The schema rejects values outside its CHECK constraints.
	result := runCLI(t, db.env, append([]string{"status"}, append(p, "--id", fmt.Sprint(task.ID), "--status", "wip")...)...)
	if result.exitCode == 0 {
		t.Errorf("status wip should fail")
	}
}

func TestIntegrationShow(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)
	id := func(item itemJSON) string { return strconv.FormatInt(item.ID, 10) }
	blocker := db.create("blocker", "--project", project, "--title", "Token store is shared", "--body", "Ask for our own.")
	task := db.create("task", "--project", project, "--title", "Split the token store")
	note := db.create("note", "--project", project, "--title", "Unrelated")
	other := db.create("note", "--project", project+"-other", "--title", "Other project")
	fixes := db.ok("link", "--project", project, "--from", id(task), "--to", id(blocker), "--type", "fixes")
	relates := db.ok("link", "--project", project, "--from", id(blocker), "--to", id(note), "--type", "relates_to")
	db.ok("link", "--project", project, "--from", id(task), "--to", id(note), "--type", "relates_to")
	ref := db.ok("ref", "--project", project, "--item", id(blocker), "--kind", "file", "--path", "store.go", "--line-start", "10")
	db.ok("ref", "--project", project, "--item", id(note), "--kind", "file", "--path", "other.go")

	// The item is what list prints, plus the links in both directions and the refs.
	var shown map[string]json.RawMessage
	decodeJSON(t, db.ok("show", "--project", project, "--id", id(blocker)), &shown)
	sameJSON(t, "links", string(shown["links"]), "["+fixes+","+relates+"]")
	sameJSON(t, "refs", string(shown["refs"]), "["+ref+"]")
	sameJSON(t, "body", string(shown["body_md"]), `"Ask for our own."`)
	delete(shown, "links")
	delete(shown, "refs")
	item, err := json.Marshal(shown)
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "item", "["+string(item)+"]", db.ok("list", "--project", project, "--type", "blocker"))

	// Without links or refs, both are empty arrays.
	shown = nil
	decodeJSON(t, db.ok("show", "--project", other.ProjectKey, "--id", id(other)), &shown)
	sameJSON(t, "no links", string(shown["links"]), "[]")
	sameJSON(t, "no refs", string(shown["refs"]), "[]")

	// A missing item and an item from another project must look identical.
	for _, missing := range []string{id(other), "999999999"} {
		result := runCLI(t, db.env, "show", "--project", project, "--id", missing)
		if result.exitCode != 1 || result.stdout != "" || strings.TrimSpace(result.stderr) != "item not found in this project" {
			t.Errorf("show %s: exit %d, stdout %q, stderr %q", missing, result.exitCode, result.stdout, result.stderr)
		}
	}
}

func TestIntegrationSearchCompact(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)
	id := func(item itemJSON) string { return strconv.FormatInt(item.ID, 10) }
	// Accented letters take two bytes: the excerpt must not cut one in half.
	long := strings.Repeat("ã", 400)
	excerpt := db.create("note", "--project", project, "--title", "Token refill", "--body", long, "--area", "api")
	summary := db.create("add", "--project", project, "--type", "decision", "--title", "Token bucket", "--summary", "One per API key.", "--body", long)

	search := []string{"search", "--project", project, "--query", "token"}
	var compact []map[string]any
	decodeJSON(t, db.ok(append(search, "--compact")...), &compact)
	got := map[string]map[string]any{}
	for _, item := range compact {
		got[strconv.FormatFloat(item["id"].(float64), 'f', -1, 64)] = item
		for _, key := range []string{"body_md", "metadata"} {
			if _, ok := item[key]; ok {
				t.Errorf("compact item has %s: %v", key, item)
			}
		}
	}
	if len(got) != 2 {
		t.Fatalf("compact search: %v, want both items", compact)
	}
	if want := strings.Repeat("ã", 177) + "..."; got[id(excerpt)]["summary"] != want {
		t.Errorf("without a summary: %q, want an excerpt of the body", got[id(excerpt)]["summary"])
	}
	if got[id(excerpt)]["area"] != "api" || got[id(excerpt)]["item_type"] != "note" {
		t.Errorf("compact item: %v", got[id(excerpt)])
	}
	if got[id(summary)]["summary"] != "One per API key." {
		t.Errorf("with a summary: %v", got[id(summary)]["summary"])
	}

	// Plain search still returns full items.
	var full []map[string]any
	decodeJSON(t, db.ok(search...), &full)
	if len(full) != 2 || full[0]["body_md"] != long || full[0]["metadata"] == nil {
		t.Errorf("plain search must return full items: %v", full)
	}
	if out := db.ok("search", "--project", project, "--query", "nomatch", "--compact"); strings.TrimSpace(out) != "[]" {
		t.Errorf("no match: %q, want []", out)
	}
}

func TestIntegrationImportPurgeRename(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)
	renamed := project + "-renamed"
	handoff := filepath.Join(t.TempDir(), "HANDOFF.md")
	writeFile(t, handoff, "# Handoff\n\nIntro.\n\n## Decisions\n\nKeep it.\n\n## Next steps\n\n- write tests\n")

	var imported struct {
		Items []itemJSON `json:"items"`
		Links []any      `json:"links"`
	}
	decodeJSON(t, db.ok("import-handoff", "--project", project, "--file", handoff), &imported)
	if len(imported.Items) != 2 || imported.Items[0].ItemType != "decision" || imported.Items[1].ItemType != "task" || len(imported.Links) != 2 {
		t.Fatalf("import: %+v", imported)
	}
	db.create("decision", "--project", project, "--title", "A manual decision")

	result := runCLI(t, db.env, "purge-imports", "--project", project)
	if result.exitCode == 0 || !strings.Contains(result.stderr, "would delete 3 items") {
		t.Fatalf("purge without --yes: exit %d, stderr %q", result.exitCode, result.stderr)
	}
	db.ok("purge-imports", "--project", project, "--yes")

	var items []itemJSON
	decodeJSON(t, db.ok("list", "--project", project), &items)
	if len(items) != 1 || items[0].Title != "A manual decision" {
		t.Fatalf("after purge: %+v", items)
	}

	var renameOut struct {
		Updated struct{ Items int64 } `json:"updated"`
	}
	decodeJSON(t, db.ok("rename-project", "--from", project, "--to", renamed, "--yes"), &renameOut)
	if renameOut.Updated.Items != 1 {
		t.Fatalf("rename: %+v", renameOut)
	}
	decodeJSON(t, db.ok("list", "--project", project), &items)
	if len(items) != 0 {
		t.Errorf("old key still has items: %+v", items)
	}
	decodeJSON(t, db.ok("list", "--project", renamed), &items)
	if len(items) != 1 {
		t.Errorf("new key: %+v", items)
	}
}

func TestIntegrationSemanticSearch(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)
	target := db.create("decision", "--project", project, "--title", "Use a token bucket per API key", "--body", "Token bucket refill smooths burst traffic.")
	db.create("note", "--project", project, "--title", "Log format", "--body", "Structured JSON logs with request ids.")

	db.ok("chunk-items", "--project", project)
	var synced map[string]any
	decodeJSON(t, db.ok("embed-sync", "--project", project, "--provider", "hash"), &synced)

	var out struct {
		Hits []struct {
			ItemID int64   `json:"item_id"`
			Score  float64 `json:"score"`
		} `json:"hits"`
	}
	decodeJSON(t, db.ok("semantic-search", "--project", project, "--query", "token bucket burst", "--provider", "hash", "--limit", "1"), &out)
	if len(out.Hits) != 1 || out.Hits[0].ItemID != target.ID {
		t.Fatalf("semantic-search: %+v (synced %v)", out, synced)
	}
}

type semanticHit struct {
	ItemID int64 `json:"item_id"`
	Chunk  struct {
		ChunkText      string `json:"chunk_text"`
		EmbeddingModel string `json:"embedding_model"`
	} `json:"chunk"`
}

func (db testDB) semanticSearch(project, query string, flags ...string) []semanticHit {
	db.t.Helper()
	var out struct {
		Hits []semanticHit `json:"hits"`
	}
	decodeJSON(db.t, db.ok(append([]string{"semantic-search", "--project", project, "--query", query}, flags...)...), &out)
	return out.Hits
}

func TestIntegrationSemanticSearchComparesOneModel(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)
	if hits := db.semanticSearch(project, "token bucket"); len(hits) != 0 {
		t.Errorf("a project without embeddings: %+v, want no hits", hits)
	}

	// Two models with vectors of the same size, as in a half-finished switch.
	first := db.create("decision", "--project", project, "--title", "Use a token bucket")
	db.ok("chunk-items", "--project", project)
	db.ok("embed-sync", "--project", project, "--model", "model-a")
	second := db.create("note", "--project", project, "--title", "Use a token bucket")
	db.ok("chunk-items", "--project", project, "--type", "note")
	db.ok("embed-sync", "--project", project, "--model", "model-b")

	for model, want := range map[string]int64{"model-a": first.ID, "model-b": second.ID} {
		hits := db.semanticSearch(project, "token bucket", "--model", model)
		if len(hits) != 1 || hits[0].ItemID != want || hits[0].Chunk.EmbeddingModel != model {
			t.Errorf("%s: hits %+v, want only item %d", model, hits, want)
		}
	}
	// Filters that match nothing are not a missing model.
	if hits := db.semanticSearch(project, "token bucket", "--model", "model-a", "--type", "note"); len(hits) != 0 {
		t.Errorf("model-a has no notes: %+v", hits)
	}

	search := []string{"semantic-search", "--project", project, "--query", "token bucket", "--model", "model-c"}
	result := runCLI(t, db.env, search...)
	if result.exitCode != 1 || result.stdout != "" || !strings.Contains(result.stderr, `none from model "model-c"`) || !strings.Contains(result.stderr, "embed-sync --all") {
		t.Fatalf("unknown model: exit %d, stdout %q, stderr %q", result.exitCode, result.stdout, result.stderr)
	}
	// What the error suggests works.
	db.ok("embed-sync", "--project", project, "--all", "--provider", "hash", "--model", "model-c")
	if hits := db.semanticSearch(project, "token bucket", "--model", "model-c"); len(hits) != 2 {
		t.Errorf("after embed-sync with model-c: %+v, want both items", hits)
	}
}

func TestIntegrationEmbedSyncAll(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)
	target := db.create("decision", "--project", project, "--title", "Use a token bucket")
	db.create("note", "--project", project, "--title", "Log format")

	sync := []string{"embed-sync", "--project", project, "--all", "--provider", "hash", "--batch-size", "1"}
	first := runCLI(t, db.env, sync...)
	if first.exitCode != 0 || !strings.Contains(first.stderr, "embedded 2 chunks") {
		t.Fatalf("exit %d, stderr %q, want progress on stderr", first.exitCode, first.stderr)
	}
	sameJSON(t, "first run", first.stdout, `{"project_key":"`+project+`","provider":"hash","model":"hash-1536",
		"items_checked":2,"items_rechunked":2,"chunks_embedded":2,"dimensions":1536}`)
	sameJSON(t, "second run", db.ok(sync...), `{"project_key":"`+project+`","provider":"hash","model":"hash-1536",
		"items_checked":2,"items_rechunked":0,"chunks_embedded":0}`)
	if hits := db.semanticSearch(project, "token bucket", "--limit", "1"); len(hits) != 1 || hits[0].ItemID != target.ID {
		t.Errorf("semantic-search after embed-sync --all: %+v", hits)
	}
}

func TestIntegrationSemanticSearchReturnsItems(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)
	long := db.create("note", "--project", project, "--title", "Limiter", "--body",
		"The token bucket needs a clock source.\n\nToken bucket burst size is ten.\n\nEach token bucket lives in Redis.")
	short := db.create("note", "--project", project, "--title", "Logs", "--body", "Log every rejected token.")
	var chunked struct {
		ChunksWritten int `json:"chunks_written"`
	}
	decodeJSON(t, db.ok("chunk-items", "--project", project, "--max-chars", "80"), &chunked)
	if chunked.ChunksWritten != 4 {
		t.Fatalf("chunks written: %d, want 3 for the long item and 1 for the short one", chunked.ChunksWritten)
	}
	db.ok("embed-sync", "--project", project)

	// All three chunks of the long item rank above the short item.
	hits := db.semanticSearch(project, "token bucket burst size", "--limit", "2")
	if len(hits) != 2 || hits[0].ItemID != long.ID || hits[1].ItemID != short.ID {
		t.Fatalf("hits %+v, want items %d and %d", hits, long.ID, short.ID)
	}
	if !strings.Contains(hits[0].Chunk.ChunkText, "burst size is ten") {
		t.Errorf("want the best chunk of the item, got %q", hits[0].Chunk.ChunkText)
	}
	if hits := db.semanticSearch(project, "token bucket burst size", "--limit", "1"); len(hits) != 1 || hits[0].ItemID != long.ID {
		t.Errorf("--limit 1: %+v", hits)
	}
}

func TestIntegrationSupersedesWorkflow(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	project := uniqueProject(t)

	// 1. Successful atomic replacement.
	oldDecision := db.create("decision", "--project", project, "--title", "Use RabbitMQ for payment events", "--body", "Initial choice.")
	newDecision := db.create("add", "--project", project, "--type", "decision", "--status", "verified",
		"--supersedes", fmt.Sprint(oldDecision.ID), "--title", "Use Kafka for payment events", "--body", "Partitioned log.")
	if newDecision.SupersedesID == nil || *newDecision.SupersedesID != oldDecision.ID {
		t.Fatalf("expected supersedes_item_id=%d, got %v", oldDecision.ID, newDecision.SupersedesID)
	}
	if newDecision.Status != "verified" {
		t.Fatalf("expected new decision status=verified, got %q", newDecision.Status)
	}

	var items []itemJSON
	decodeJSON(t, db.ok("list", "--project", project), &items)
	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d: %+v", len(items), items)
	}
	oldItem, ok := findItem(items, oldDecision.ID)
	if !ok || oldItem.Status != "superseded" {
		t.Fatalf("expected old item %d to be superseded, got %+v (found=%v)", oldDecision.ID, oldItem, ok)
	}

	var ctxOut struct {
		RecentDecisions []itemJSON `json:"recent_decisions"`
	}
	decodeJSON(t, db.ok("context", "--project", project), &ctxOut)
	if hasID(ctxOut.RecentDecisions, oldDecision.ID) {
		t.Errorf("superseded decision %d still appears in context: %+v", oldDecision.ID, ctxOut.RecentDecisions)
	}
	if !hasID(ctxOut.RecentDecisions, newDecision.ID) {
		t.Errorf("new decision %d missing from context: %+v", newDecision.ID, ctxOut.RecentDecisions)
	}

	// 2. Already superseded target must fail without inserting.
	res := runCLI(t, db.env, "add", "--project", project, "--type", "decision",
		"--supersedes", fmt.Sprint(oldDecision.ID), "--title", "Use NATS instead")
	if res.exitCode == 0 || !strings.Contains(res.stderr, "already superseded") {
		t.Fatalf("expected already superseded error, got exit=%d stderr=%q", res.exitCode, res.stderr)
	}
	decodeJSON(t, db.ok("list", "--project", project), &items)
	if len(items) != 2 {
		t.Fatalf("expected item count to remain 2, got %d", len(items))
	}

	// 3. Missing target must fail without inserting.
	res = runCLI(t, db.env, "add", "--project", project, "--type", "decision",
		"--supersedes", "999999999", "--title", "Replace missing target")
	if res.exitCode == 0 || !strings.Contains(res.stderr, "does not exist") {
		t.Fatalf("expected missing target error, got exit=%d stderr=%q", res.exitCode, res.stderr)
	}
	decodeJSON(t, db.ok("list", "--project", project), &items)
	if len(items) != 2 {
		t.Fatalf("expected item count to remain 2, got %d", len(items))
	}

	// 4. Archived target must fail without inserting.
	archived := db.create("decision", "--project", project, "--title", "Archived decision")
	db.ok("status", "--project", project, "--id", fmt.Sprint(archived.ID), "--status", "archived")
	res = runCLI(t, db.env, "add", "--project", project, "--type", "decision",
		"--supersedes", fmt.Sprint(archived.ID), "--title", "Replace archived target")
	if res.exitCode == 0 || !strings.Contains(res.stderr, "archived") {
		t.Fatalf("expected archived target error, got exit=%d stderr=%q", res.exitCode, res.stderr)
	}
	decodeJSON(t, db.ok("list", "--project", project), &items)
	if len(items) != 3 {
		t.Fatalf("expected item count to remain 3, got %d", len(items))
	}

	// 5. Wrong-project target must fail without modifying either project.
	otherProject := project + "-other"
	otherItem := db.create("decision", "--project", otherProject, "--title", "Decision in another project")
	res = runCLI(t, db.env, "add", "--project", project, "--type", "decision",
		"--supersedes", fmt.Sprint(otherItem.ID), "--title", "Cross-project supersede")
	if res.exitCode == 0 || !strings.Contains(res.stderr, "belongs to project") {
		t.Fatalf("expected cross-project error, got exit=%d stderr=%q", res.exitCode, res.stderr)
	}
	decodeJSON(t, db.ok("list", "--project", project), &items)
	if len(items) != 3 {
		t.Fatalf("expected target project item count to remain 3, got %d", len(items))
	}
	var otherItems []itemJSON
	decodeJSON(t, db.ok("list", "--project", otherProject), &otherItems)
	if len(otherItems) != 1 || otherItems[0].Status != "verified" {
		t.Fatalf("expected other project item unchanged, got %+v", otherItems)
	}

	// 6. Insert failure inside transaction must roll back and leave target unchanged.
	live := db.create("decision", "--project", project, "--title", "Live decision protected by rollback")
	res = runCLI(t, db.env, "add", "--project", project, "--type", "decision",
		"--supersedes", fmt.Sprint(live.ID), "--status", "invalid-status", "--title", "Should fail insert")
	if res.exitCode == 0 {
		t.Fatalf("expected invalid status insert to fail")
	}
	decodeJSON(t, db.ok("list", "--project", project), &items)
	if len(items) != 4 {
		t.Fatalf("expected item count to remain 4 after rollback, got %d", len(items))
	}
	liveAfter, ok := findItem(items, live.ID)
	if !ok || liveAfter.Status != "verified" {
		t.Fatalf("expected target item %d to remain verified after rollback, got %+v", live.ID, liveAfter)
	}
}

func findItem(items []itemJSON, id int64) (itemJSON, bool) {
	for _, item := range items {
		if item.ID == id {
			return item, true
		}
	}
	return itemJSON{}, false
}

func hasID(items []itemJSON, id int64) bool {
	for _, item := range items {
		if item.ID == id {
			return true
		}
	}
	return false
}

func decodeJSON(t *testing.T, raw string, target any) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), target); err != nil {
		t.Fatalf("decode JSON: %v\n%s", err, raw)
	}
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
