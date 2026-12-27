package main

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestFriendlySchemaError(t *testing.T) {
	t.Run("missing ops_memory table", func(t *testing.T) {
		raw := fmt.Errorf("list checkpoints: %w", &pgconn.PgError{
			Code:    "42P01",
			Message: `relation "ops_memory.memory_items" does not exist`,
		})
		got := friendlySchemaError(raw)
		if got.Error() != missingSchemaMessage {
			t.Fatalf("got %q, want %q", got.Error(), missingSchemaMessage)
		}
	})

	t.Run("missing ops_memory schema", func(t *testing.T) {
		raw := fmt.Errorf("vector-init: %w", &pgconn.PgError{
			Code:    "3F000",
			Message: `schema "ops_memory" does not exist`,
		})
		got := friendlySchemaError(raw)
		if got.Error() != missingSchemaMessage {
			t.Fatalf("got %q, want %q", got.Error(), missingSchemaMessage)
		}
	})

	t.Run("other table unchanged", func(t *testing.T) {
		raw := &pgconn.PgError{
			Code:    "42P01",
			Message: `relation "public.other" does not exist`,
		}
		got := friendlySchemaError(raw)
		if !errors.Is(got, raw) {
			t.Fatalf("expected original error, got %v", got)
		}
	})

	t.Run("other sqlstate unchanged", func(t *testing.T) {
		raw := &pgconn.PgError{
			Code:    "23505",
			Message: `duplicate key value violates unique constraint`,
		}
		got := friendlySchemaError(raw)
		if !errors.Is(got, raw) {
			t.Fatalf("expected original error, got %v", got)
		}
	})

	t.Run("non-pg error unchanged", func(t *testing.T) {
		raw := errors.New("connection refused")
		got := friendlySchemaError(raw)
		if !errors.Is(got, raw) {
			t.Fatalf("expected original error, got %v", got)
		}
	})
}
