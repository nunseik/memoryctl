package main

import (
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

const missingSchemaMessage = `this database has no memoryctl schema: run "memoryctl init", or check MEMORY_DATABASE_URL`

// friendlySchemaError replaces raw PostgreSQL missing-schema/table errors for
// ops_memory with an actionable message while leaving all other errors intact.
func friendlySchemaError(err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.Code {
	case "42P01":
		if strings.Contains(pgErr.Message, "ops_memory.") || strings.EqualFold(pgErr.SchemaName, "ops_memory") {
			return errors.New(missingSchemaMessage)
		}
	case "3F000":
		if strings.Contains(pgErr.Message, "ops_memory") || strings.EqualFold(pgErr.SchemaName, "ops_memory") {
			return errors.New(missingSchemaMessage)
		}
	}
	return err
}
