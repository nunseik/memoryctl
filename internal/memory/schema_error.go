package memory

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrNoSchema means the database has no ops_memory tables. It leaves out the
// database URL, which can contain a password.
var ErrNoSchema = errors.New(`this database has no memoryctl schema: run "memoryctl init", or check MEMORY_DATABASE_URL`)

// ExplainMissingSchema returns ErrNoSchema if err is PostgreSQL reporting that
// ops_memory or one of its tables does not exist. It returns any other error
// unchanged.
func ExplainMissingSchema(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.Code {
	case "42P01", "3F000": // undefined_table, invalid_schema_name
		// PostgreSQL fills no schema field for these codes, so the name is
		// only in the message.
		if strings.Contains(pgErr.Message, "ops_memory") {
			return ErrNoSchema
		}
	}
	return err
}
