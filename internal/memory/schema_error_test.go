package memory

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestExplainMissingSchema(t *testing.T) {
	for _, tc := range []struct {
		code, message string
		noSchema      bool
	}{
		{"42P01", `relation "ops_memory.memory_items" does not exist`, true},
		{"3F000", `schema "ops_memory" does not exist`, true},
		{"42P01", `relation "public.users" does not exist`, false},
		{"3F000", `schema "other" does not exist`, false},
		{"42501", `permission denied for schema ops_memory`, false},
		{"42703", `column "x" of relation "ops_memory.memory_items" does not exist`, false},
	} {
		err := fmt.Errorf("list items: %w", &pgconn.PgError{Code: tc.code, Message: tc.message})
		want := err
		if tc.noSchema {
			want = ErrNoSchema
		}
		if got := ExplainMissingSchema(err); got != want {
			t.Errorf("%s %s: got %v", tc.code, tc.message, got)
		}
	}

	if err := ExplainMissingSchema(nil); err != nil {
		t.Errorf("nil: got %v", err)
	}
	other := errors.New("ops_memory is not mentioned by PostgreSQL here")
	if got := ExplainMissingSchema(other); got != other {
		t.Errorf("other error: got %v", got)
	}
}
