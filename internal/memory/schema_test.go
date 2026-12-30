package memory

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Two processes may run init on the same new database, as the test packages do.
func TestInitSchemaConcurrent(t *testing.T) {
	adminURL := os.Getenv("MEMORYCTL_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("set MEMORYCTL_TEST_DATABASE_URL to run PostgreSQL store tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer admin.Close(context.Background())
	name := fmt.Sprintf("memoryctl_init_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("drop database: %v", err)
		}
	}()

	databaseURL, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parse MEMORYCTL_TEST_DATABASE_URL: %v", err)
	}
	databaseURL.Path = "/" + name

	const processes = 8
	stores := make([]*Store, processes)
	for i := range stores {
		if stores[i], err = NewStore(ctx, Config{DatabaseURL: databaseURL.String()}); err != nil {
			t.Fatalf("open store: %v", err)
		}
		defer stores[i].Close()
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, processes)
	for i, store := range stores {
		wg.Go(func() {
			<-start
			errs[i] = store.InitSchema(ctx, "")
		})
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("init %d: %v", i, err)
		}
	}
}
