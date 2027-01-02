package postgres

import (
	"fmt"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/pgschema"
	"gorm.io/gorm"
)

// VerifyNativeSchema checks the current PostgreSQL profile, including the
// versioned Effect phase constraint, without reading or changing business rows.
func VerifyNativeSchema(db *gorm.DB) error {
	if db == nil {
		return ErrNilDatabase
	}
	if err := pgschema.Verify(db, Models()); err != nil {
		return fmt.Errorf("%w: %w", ErrUnsupportedSchema, err)
	}
	return rejectRetiredTables(db)
}
