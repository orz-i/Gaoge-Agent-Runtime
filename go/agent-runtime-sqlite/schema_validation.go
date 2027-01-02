package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type schemaQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// VerifyNativeSchema checks the version, foreign keys and complete private
// SQLite DDL. It never changes journal mode or reads business records.
func VerifyNativeSchema(ctx context.Context, db *sql.DB) error {
	if err := checkConnection(ctx, db, schemaVersion); err != nil {
		return err
	}
	// The SQLite runtime owns the whole private database, not merely its
	// expected tables. Unknown persistent objects (notably triggers) can
	// change a successful INSERT into a missing or altered durable record.
	type schemaObject struct{ kind, name string }
	expected := make(map[schemaObject]struct{}, len(schemaDDL))
	for _, ddl := range schemaDDL {
		parts := strings.Fields(ddl)
		if len(parts) < 3 {
			return fmt.Errorf("%w: malformed expected DDL", ErrUnsupportedSchema)
		}
		kind, name := strings.ToLower(parts[1]), parts[2]
		if strings.EqualFold(parts[1], "UNIQUE") && len(parts) >= 4 && strings.EqualFold(parts[2], "INDEX") {
			kind, name = "index", parts[3]
		}
		expected[schemaObject{kind, name}] = struct{}{}
		var actual string
		err := db.QueryRowContext(ctx, "SELECT sql FROM sqlite_master WHERE type=? AND name=?", kind, name).Scan(&actual)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: missing %s %s", ErrUnsupportedSchema, kind, name)
		}
		if err != nil {
			return err
		}
		// SQLite preserves the defining SQL. Folding case or internal
		// whitespace would also change string literals in constraints.
		if strings.TrimSpace(actual) != strings.TrimSpace(ddl) {
			return fmt.Errorf("%w: unexpected %s definition for %s", ErrUnsupportedSchema, kind, name)
		}
	}
	rows, err := db.QueryContext(ctx, "SELECT type,name FROM sqlite_master WHERE type IN ('table','index','view','trigger')")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var kind, name string
		if err := rows.Scan(&kind, &name); err != nil {
			return err
		}
		// SQLite's implicit UNIQUE/PRIMARY KEY indexes use the reserved
		// sqlite_ prefix. Do not use LIKE 'sqlite_%': '_' is a wildcard.
		if strings.HasPrefix(strings.ToLower(name), "sqlite_") {
			continue
		}
		if _, ok := expected[schemaObject{kind, name}]; !ok {
			return fmt.Errorf("%w: unexpected %s %s", ErrUnsupportedSchema, kind, name)
		}
	}
	return rows.Err()
}
