// Package transaction checks the caller-owned transaction boundary shared by
// the Postgres adapters. A plain pool cannot retain a row lock across calls.
package transaction

import (
	"context"

	"gorm.io/gorm"
)

func Require(ctx context.Context, tx *gorm.DB) error {
	if ctx == nil || tx == nil || tx.Statement == nil || tx.Config == nil || tx.Dialector == nil || tx.Name() != "postgres" {
		return gorm.ErrInvalidTransaction
	}
	if tx.Error != nil {
		return tx.Error
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return gorm.ErrInvalidTransaction
	}
	return ctx.Err()
}
