package main

import (
	"path/filepath"
	"strings"
	"testing"
)

const noSchemaMessage = `this database has no memoryctl schema: run "memoryctl init", or check MEMORY_DATABASE_URL`

func TestIntegrationMissingSchema(t *testing.T) {
	t.Parallel()
	databaseURL, _ := newTestDatabase(t)
	db := testDB{t: t, env: []string{"MEMORY_DATABASE_URL=" + databaseURL, "MEMORY_EMBEDDING_COMMAND=" + fakeEmbedder(3)}}

	dir := t.TempDir()
	handoff := filepath.Join(dir, "handoff.md")
	writeFile(t, handoff, "# Handoff\n\n## Decisions\n\n- Use a token bucket\n")
	// What vector-init runs once pgvector is installed. It fails with another
	// SQLSTATE than a query does, and needs no pgvector to do so.
	alterTable := filepath.Join(dir, "alter.sql")
	writeFile(t, alterTable, "ALTER TABLE ops_memory.memory_chunks ADD COLUMN embedding text;")

	// The group ends when all its parallel commands have, before init runs below.
	t.Run("commands", func(t *testing.T) {
		for _, args := range [][]string{
			{"context", "--project", "demo"},
			{"note", "--project", "demo", "--title", "x"},
			{"add", "--project", "demo", "--type", "decision", "--title", "x", "--supersedes", "1"},
			{"list", "--project", "demo"},
			{"search", "--project", "demo", "--query", "x"},
			{"show", "--project", "demo", "--id", "1"},
			{"checkpoints", "--project", "demo"},
			{"status", "--project", "demo", "--id", "1", "--status", "resolved"},
			{"link", "--project", "demo", "--from", "1", "--to", "2", "--type", "fixes"},
			{"ref", "--project", "demo", "--item", "1", "--kind", "file", "--path", "a.go"},
			{"chunk-items", "--project", "demo"},
			{"embed-sync", "--project", "demo", "--provider", "hash"},
			{"embed-sync", "--project", "demo", "--all", "--provider", "hash"},
			{"semantic-search", "--project", "demo", "--query", "x", "--provider", "hash"},
			{"import-handoff", "--project", "demo", "--file", handoff},
			{"purge-imports", "--project", "demo", "--yes"},
			{"rename-project", "--from", "demo", "--to", "demo2", "--yes"},
			{"vector-init", "--vector-file", alterTable},
		} {
			t.Run(args[0], func(t *testing.T) {
				t.Parallel()
				result := runCLI(t, db.env, args...)
				if result.exitCode != 1 || strings.TrimSpace(result.stderr) != noSchemaMessage {
					t.Errorf("%v: exit %d, stderr %q", args, result.exitCode, result.stderr)
				}
			})
		}
	})

	client := db.startMCP("demo", "--embedding-model", "fake")
	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"context", nil},
		{"search", map[string]any{"query": "x"}},
		{"semantic_search", map[string]any{"query": "x"}},
		{"get", map[string]any{"id": 1}},
		{"record", map[string]any{"type": "note", "title": "x"}},
		{"set_status", map[string]any{"id": 1, "status": "resolved"}},
		{"link", map[string]any{"from": 1, "to": 2, "type": "fixes"}},
		{"ref", map[string]any{"item": 1, "kind": "file", "path": "a.go"}},
	} {
		if text, isError := client.call(call.tool, call.args); !isError || text != noSchemaMessage {
			t.Errorf("%s: error %v, text %q", call.tool, isError, text)
		}
	}

	// init is the fix, so its own errors stay as they are.
	result := runCLI(t, db.env, "init", "--schema", alterTable)
	if result.exitCode != 1 || !strings.Contains(result.stderr, "SQLSTATE 3F000") {
		t.Errorf("init with a broken schema file: exit %d, stderr %q", result.exitCode, result.stderr)
	}

	// The running server recovers as soon as init has run.
	db.ok("init")
	db.ok("context", "--project", "demo")
	client.ok("context", nil)
}
