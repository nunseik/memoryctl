package main

import (
	"context"
	"fmt"
	"os"
	"testing"

	projectmemory "github.com/nunseik/memoryctl/internal/memory"
)

// Closed items must not take the place of open ones: context reads only a few
// items of each type, so it has to leave closed ones out before it counts.
func TestIntegrationContextSkipsClosedItems(t *testing.T) {
	t.Parallel()
	db := requireDB(t)
	// Closed items are created through the store: starting the CLI for each of
	// them is slow with the race detector.
	ctx := context.Background()
	store, err := projectmemory.NewStore(ctx, projectmemory.Config{DatabaseURL: os.Getenv("MEMORYCTL_TEST_DATABASE_URL")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	type contextJSON struct {
		LatestCheckpoint *itemJSON  `json:"latest_checkpoint"`
		OpenBlockers     []itemJSON `json:"open_blockers"`
		RecentDecisions  []itemJSON `json:"recent_decisions"`
		ActiveTasks      []itemJSON `json:"active_tasks"`
		RelevantHits     []itemJSON `json:"relevant_hits"`
	}
	list := func(output contextJSON, kind string) []itemJSON {
		switch kind {
		case "blocker":
			return output.OpenBlockers
		case "decision":
			return output.RecentDecisions
		case "task":
			return output.ActiveTasks
		case "note":
			return output.RelevantHits
		}
		if output.LatestCheckpoint == nil {
			return nil
		}
		return []itemJSON{*output.LatestCheckpoint}
	}

	tests := []struct {
		name        string
		kind        string
		query       string
		closed      int
		closeStatus string
	}{
		{"blockers", "blocker", "", 12, "resolved"},
		{"decisions", "decision", "", 8, "archived"},
		{"tasks", "task", "", 12, "resolved"},
		{"checkpoint", "checkpoint", "", 1, "archived"},
		{"blockers with query", "blocker", "bucket", 20, "resolved"},
		{"decisions with query", "decision", "bucket", 20, "superseded"},
		{"notes with query", "note", "bucket", 20, "archived"},
	}
	for index, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			db := testDB{t: t, env: db.env}
			project := fmt.Sprintf("%s-%d", uniqueProject(t), index)
			open := db.create(test.kind, "--project", project, "--title", "Token bucket still open")
			for n := range test.closed {
				// The repeated word ranks closed items first in a search.
				input, err := quickAddInput(project, test.kind, fmt.Sprintf("Bucket bucket bucket %d", n), "")
				if err != nil {
					t.Fatal(err)
				}
				item, err := store.CreateItem(ctx, input)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := store.UpdateItemStatus(ctx, project, item.ID, test.closeStatus); err != nil {
					t.Fatal(err)
				}
			}

			args := []string{"context", "--project", project}
			if test.query != "" {
				args = append(args, "--query", test.query)
			}
			var output contextJSON
			decodeJSON(t, db.ok(args...), &output)
			if got := list(output, test.kind); len(got) != 1 || got[0].ID != open.ID {
				t.Errorf("context should show only item %d, got %+v", open.ID, got)
			}

			// Browsing still returns closed items.
			var all []itemJSON
			decodeJSON(t, db.ok("list", "--project", project, "--limit", "50"), &all)
			if len(all) != test.closed+1 {
				t.Errorf("list returned %d items, want %d", len(all), test.closed+1)
			}
			if test.kind == "checkpoint" {
				decodeJSON(t, db.ok("checkpoints", "--project", project), &all)
				if len(all) != test.closed+1 {
					t.Errorf("checkpoints returned %d items, want %d", len(all), test.closed+1)
				}
			}
			if test.query != "" {
				decodeJSON(t, db.ok("search", "--project", project, "--query", test.query, "--limit", "50"), &all)
				if len(all) != test.closed+1 {
					t.Errorf("search returned %d items, want %d", len(all), test.closed+1)
				}
			}
		})
	}
}
