package memory

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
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
