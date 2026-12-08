package memory

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nunseik/memoryctl/schema"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("MEMORYCTL_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set MEMORYCTL_TEST_DATABASE_URL to run PostgreSQL store tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	store, err := NewStore(ctx, Config{DatabaseURL: url})
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(store.Close)

	if err := store.InitSchema(ctx, ""); err != nil {
		t.Fatalf("init schema: %v", err)
	}
	return store
}

func uniqueTestProject(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("store-test-%s-%d", strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-")), time.Now().UnixNano())
}

func TestCoreSchemaContainsBackfill(t *testing.T) {
	statements, err := splitSQLStatements(schema.Core)
	if err != nil {
		t.Fatalf("splitSQLStatements(schema.Core): %v", err)
	}
	if len(statements) == 0 {
		t.Fatal("expected statements in schema.Core")
	}

	var found bool
	for _, stmt := range statements {
		if strings.Contains(stmt, "UPDATE ops_memory.memory_items old") &&
			strings.Contains(stmt, "SET status = 'superseded'") &&
			strings.Contains(stmt, "new.supersedes_item_id = old.id") &&
			strings.Contains(stmt, "new.project_key = old.project_key") &&
			strings.Contains(stmt, "old.status NOT IN ('superseded', 'archived')") &&
			strings.Contains(stmt, "new.status NOT IN ('superseded', 'archived')") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("v0.2.0 supersession backfill statement not found in schema.Core")
	}
}

func TestCreateItemSupersedesRollback(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	cases := []struct {
		name     string
		failStep string
	}{
		{name: "rollback after insert before status update", failStep: "after_insert"},
		{name: "rollback after status update before commit", failStep: "after_update"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			project := uniqueTestProject(t)
			oldItem, err := store.CreateItem(ctx, CreateItemInput{
				ProjectKey: project,
				ItemType:   "decision",
				Status:     "verified",
				Title:      "Original decision",
			})
			if err != nil {
				t.Fatalf("create old item: %v", err)
			}

			store.supersedeTestHook = func(step string) error {
				if step == tc.failStep {
					return fmt.Errorf("simulated failure at %s", step)
				}
				return nil
			}
			t.Cleanup(func() { store.supersedeTestHook = nil })

			_, err = store.CreateItem(ctx, CreateItemInput{
				ProjectKey:       project,
				ItemType:         "decision",
				Status:           "verified",
				Title:            "Replacement decision",
				SupersedesItemID: &oldItem.ID,
			})
			if err == nil {
				t.Fatalf("expected error from simulated failure at %s", tc.failStep)
			}

			store.supersedeTestHook = nil
			items, err := store.ListItems(ctx, ListItemsFilter{ProjectKey: project, Limit: 20})
			if err != nil {
				t.Fatalf("list items after rollback: %v", err)
			}
			if len(items) != 1 {
				t.Fatalf("expected 1 item after rollback, got %d: %+v", len(items), items)
			}
			if items[0].ID != oldItem.ID || items[0].Status != "verified" {
				t.Fatalf("expected original item %d to stay verified, got %+v", oldItem.ID, items[0])
			}
		})
	}
}

func TestCreateItemSupersedesConcurrent(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	project := uniqueTestProject(t)

	target, err := store.CreateItem(ctx, CreateItemInput{
		ProjectKey: project,
		ItemType:   "decision",
		Status:     "verified",
		Title:      "Initial concurrent decision",
	})
	if err != nil {
		t.Fatalf("create target item: %v", err)
	}

	const workers = 2
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	created := make(chan *Item, workers)

	for i := 0; i < workers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			item, err := store.CreateItem(ctx, CreateItemInput{
				ProjectKey:       project,
				ItemType:         "decision",
				Status:           "verified",
				Title:            fmt.Sprintf("Concurrent replacement %d", i),
				SupersedesItemID: &target.ID,
			})
			if err != nil {
				errs <- err
				return
			}
			created <- item
		}()
	}

	close(start)
	wg.Wait()
	close(errs)
	close(created)

	var errList []error
	for err := range errs {
		errList = append(errList, err)
	}
	var createdList []*Item
	for item := range created {
		createdList = append(createdList, item)
	}

	if len(createdList) != 1 || len(errList) != 1 {
		t.Fatalf("expected 1 winner and 1 error, got created=%d errs=%v", len(createdList), errList)
	}
	if !strings.Contains(errList[0].Error(), "already superseded") {
		t.Fatalf("expected already superseded error, got: %v", errList[0])
	}

	items, err := store.ListItems(ctx, ListItemsFilter{ProjectKey: project, Limit: 20})
	if err != nil {
		t.Fatalf("list items: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 items in project, got %d: %+v", len(items), items)
	}
	for _, item := range items {
		if item.ID == target.ID && item.Status != "superseded" {
			t.Errorf("expected target %d to be superseded, got %q", target.ID, item.Status)
		}
		if item.ID == createdList[0].ID && (item.SupersedesID == nil || *item.SupersedesID != target.ID) {
			t.Errorf("expected winner %d to supersede %d, got %v", item.ID, target.ID, item.SupersedesID)
		}
	}
}

func TestUpdateItemStatusReactivationGuard(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	project := uniqueTestProject(t)

	oldItem, err := store.CreateItem(ctx, CreateItemInput{
		ProjectKey: project,
		ItemType:   "decision",
		Status:     "verified",
		Title:      "Old decision",
	})
	if err != nil {
		t.Fatalf("create old item: %v", err)
	}
	replacement, err := store.CreateItem(ctx, CreateItemInput{
		ProjectKey:       project,
		ItemType:         "decision",
		Status:           "verified",
		Title:            "New decision",
		SupersedesItemID: &oldItem.ID,
	})
	if err != nil {
		t.Fatalf("create replacement: %v", err)
	}

	if _, err := store.UpdateItemStatus(ctx, project, oldItem.ID, "verified"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected --force guard error, got %v", err)
	}

	updated, err := store.UpdateItemStatusWithOptions(ctx, project, oldItem.ID, "verified", UpdateItemStatusOptions{Force: true})
	if err != nil {
		t.Fatalf("forced reactivation failed: %v", err)
	}
	if updated.Status != "verified" {
		t.Fatalf("expected verified status with force, got %q", updated.Status)
	}

	// Once the replacement is archived, the old superseded item can change status without --force.
	if _, err := store.UpdateItemStatus(ctx, project, oldItem.ID, "superseded"); err != nil {
		t.Fatalf("re-supersede old item: %v", err)
	}
	if _, err := store.UpdateItemStatus(ctx, project, replacement.ID, "archived"); err != nil {
		t.Fatalf("archive replacement: %v", err)
	}
	updated, err = store.UpdateItemStatus(ctx, project, oldItem.ID, "verified")
	if err != nil {
		t.Fatalf("expected reactivation without --force when replacement is archived, got %v", err)
	}
	if updated.Status != "verified" {
		t.Fatalf("expected verified status, got %q", updated.Status)
	}
}

func TestMigrationV020Backfill(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	project := uniqueTestProject(t)
	otherProject := project + "-other"

	insertLegacy := func(projectKey, status, title string, supersedesID *int64) int64 {
		t.Helper()
		var id int64
		err := store.pool.QueryRow(ctx, `
			INSERT INTO ops_memory.memory_items (
				project_key, item_type, status, title, body_md, supersedes_item_id
			)
			VALUES ($1, 'decision', $2, $3, '', $4)
			RETURNING id
		`, projectKey, status, title, supersedesID).Scan(&id)
		if err != nil {
			t.Fatalf("insert legacy item %q: %v", title, err)
		}
		return id
	}

	liveOldID := insertLegacy(project, "verified", "Old item with live replacement", nil)
	_ = insertLegacy(project, "verified", "Live replacement", &liveOldID)

	archivedOldID := insertLegacy(project, "archived", "Archived old item", nil)
	_ = insertLegacy(project, "verified", "Replacement pointing to archived item", &archivedOldID)

	alreadySupOldID := insertLegacy(project, "superseded", "Already superseded old item", nil)
	_ = insertLegacy(project, "verified", "Replacement pointing to superseded item", &alreadySupOldID)

	unreferencedID := insertLegacy(project, "open", "Unreferenced open item", nil)

	deadRepOldID := insertLegacy(project, "verified", "Old item with only dead replacements", nil)
	_ = insertLegacy(project, "superseded", "Superseded replacement", &deadRepOldID)
	_ = insertLegacy(project, "archived", "Archived replacement", &deadRepOldID)

	crossProjectOldID := insertLegacy(project, "verified", "Old item in project A", nil)
	_ = insertLegacy(otherProject, "verified", "Cross-project item in project B", &crossProjectOldID)

	// Run schema/migration via InitSchema.
	if err := store.InitSchema(ctx, ""); err != nil {
		t.Fatalf("first InitSchema backfill: %v", err)
	}

	readState := func(id int64) (string, time.Time) {
		t.Helper()
		var status string
		var updatedAt time.Time
		err := store.pool.QueryRow(ctx, `
			SELECT status, updated_at
			FROM ops_memory.memory_items
			WHERE id = $1
		`, id).Scan(&status, &updatedAt)
		if err != nil {
			t.Fatalf("read item %d: %v", id, err)
		}
		return status, updatedAt
	}

	assertStatus := func(id int64, want string) time.Time {
		t.Helper()
		got, updatedAt := readState(id)
		if got != want {
			t.Fatalf("item %d: status = %q, want %q", id, got, want)
		}
		return updatedAt
	}

	liveUpdated1 := assertStatus(liveOldID, "superseded")
	archivedUpdated1 := assertStatus(archivedOldID, "archived")
	alreadySupUpdated1 := assertStatus(alreadySupOldID, "superseded")
	unreferencedUpdated1 := assertStatus(unreferencedID, "open")
	deadRepUpdated1 := assertStatus(deadRepOldID, "verified")
	crossProjectUpdated1 := assertStatus(crossProjectOldID, "verified")

	// Running InitSchema again must be idempotent (statuses and updated_at unchanged).
	if err := store.InitSchema(ctx, ""); err != nil {
		t.Fatalf("second InitSchema backfill: %v", err)
	}

	checkUnchanged := func(id int64, wantStatus string, wantUpdated time.Time) {
		t.Helper()
		gotStatus, gotUpdated := readState(id)
		if gotStatus != wantStatus {
			t.Fatalf("item %d after second init: status = %q, want %q", id, gotStatus, wantStatus)
		}
		if !gotUpdated.Equal(wantUpdated) {
			t.Fatalf("item %d modified on second init: updated_at changed from %v to %v", id, wantUpdated, gotUpdated)
		}
	}

	checkUnchanged(liveOldID, "superseded", liveUpdated1)
	checkUnchanged(archivedOldID, "archived", archivedUpdated1)
	checkUnchanged(alreadySupOldID, "superseded", alreadySupUpdated1)
	checkUnchanged(unreferencedID, "open", unreferencedUpdated1)
	checkUnchanged(deadRepOldID, "verified", deadRepUpdated1)
	checkUnchanged(crossProjectOldID, "verified", crossProjectUpdated1)
}
