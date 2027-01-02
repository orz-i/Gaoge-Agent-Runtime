// Package harnessstore implements persistence shared by the Harness database drivers.
package harnessstore

import (
	"context"
	"errors"
	"strings"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Relational owns row mapping, CAS and replay predicates for the two database drivers.
type Relational struct {
	db      *gorm.DB
	rowLock []clause.Expression
}

// New binds the adapter's transaction locking strategy to every guarded read.
func New(db *gorm.DB, rowLock ...clause.Expression) *Relational {
	return &Relational{db: db, rowLock: rowLock}
}

func listTurnRecords[Record any, Value any](
	ctx context.Context,
	db *gorm.DB,
	turnID string,
	convert func(Record) (Value, error),
) ([]Value, error) {
	turnID = strings.TrimSpace(turnID)
	if db == nil || turnID == "" {
		return nil, harness.ErrInvalidRequest
	}
	var records []Record
	if err := db.WithContext(ctx).Where("turn_id = ?", turnID).Order("created_at ASC, id ASC").Find(&records).Error; err != nil {
		return nil, err
	}
	result := make([]Value, len(records))
	for index, record := range records {
		value, err := convert(record)
		if err != nil {
			return nil, err
		}
		result[index] = value
	}
	return result, nil
}

func createOrReplay[T any](
	ctx context.Context,
	db *gorm.DB,
	record any,
	value T,
	load func() (T, error),
	same func(T, T) bool,
) (T, bool, error) {
	var zero T
	result := db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(record)
	if result.Error != nil {
		return zero, false, result.Error
	}
	if result.RowsAffected == 1 {
		return value, true, nil
	}
	existing, err := load()
	if err != nil && !errors.Is(err, harness.ErrNotFound) {
		return zero, false, err
	}
	if err != nil || !same(existing, value) {
		return zero, false, harness.ErrConflict
	}
	return existing, false, nil
}

func (store *Relational) lockTurn(tx *gorm.DB, turnID string) error {
	var record TurnRecord
	err := tx.Clauses(store.rowLock...).Select("id").Where("id = ?", turnID).Take(&record).Error
	return mapError(err)
}

// A standalone Invocation can be created before its Turn projection.
func (store *Relational) lockAdmissionTurn(tx *gorm.DB, turnID string) error {
	err := store.lockTurn(tx, turnID)
	if errors.Is(err, harness.ErrNotFound) {
		return nil
	}
	return err
}

func mapError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return harness.ErrNotFound
	}
	return err
}
