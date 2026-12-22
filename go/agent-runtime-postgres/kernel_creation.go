package postgres

import (
	"context"
	"encoding/json"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget/sqlledger"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func pgClaimRunIdentity(tx *gorm.DB, id, payload string, owner kernel.CreationOwner) (bool, string, error) {
	row := models.KernelRunIdentityRecord{RunID: id, DecisionJSON: payload}
	if payload == "" {
		row.OwnerState = "positive"
	} else if owner.Valid() {
		row.OwnerState = "scoped"
		row.TenantID = owner.Actor.TenantID
		row.ActorID = owner.Actor.ActorID
	} else {
		row.OwnerState = "unknown"
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if result.Error != nil {
		return false, "", translateKernelError(result.Error)
	}
	if result.RowsAffected == 1 {
		return true, payload, nil
	}
	if err := tx.Where("run_id=?", id).Take(&row).Error; err != nil {
		return false, "", translateKernelError(err)
	}
	if err := validateFrozenIdentity(row); err != nil {
		return false, "", err
	}
	return false, row.DecisionJSON, nil
}

// Validate the immutable claim before using its outcome, including on a retry.
func validateFrozenIdentity(row models.KernelRunIdentityRecord) error {
	if row.OwnerState == "positive" && row.RunID != "" && row.DecisionJSON == "" && row.TenantID == "" && row.ActorID == "" {
		return nil
	}
	d, err := kernel.DecodeCreationDecision(row.RunID, row.DecisionJSON)
	if err == nil {
		switch row.OwnerState {
		case "scoped":
			if d.Owner.Valid() && row.TenantID == d.Owner.Actor.TenantID && row.ActorID == d.Owner.Actor.ActorID {
				return nil
			}
		case "unknown":
			if d.Owner == (kernel.CreationOwner{}) && row.TenantID == "" && row.ActorID == "" {
				return nil
			}
		}
	}
	return kernel.ErrConflict
}

func pgReserveRunIdentity(tx *gorm.DB, id string) error {
	fresh, prior, err := pgClaimRunIdentity(tx, id, "", kernel.CreationOwner{})
	if err != nil || fresh {
		return err
	}
	c, err := kernel.DecodeCreationDecision(id, prior)
	if err != nil {
		return err
	}
	return c.Rejection()
}

func (s *KernelStore) DecideBeforeCreate(ctx context.Context, q kernel.RunCreationDecision) (kernel.RunCreationDecision, error) {
	var zero, result kernel.RunCreationDecision
	if s == nil || s.db == nil || ctx == nil || !q.Valid() {
		return zero, kernel.ErrInvalidInput
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return zero, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		fresh, prior, e := pgClaimRunIdentity(tx, q.RunID, string(raw), q.Owner)
		if e != nil {
			return e
		}
		var existing int64
		if e = tx.Model(&models.KernelRunRecord{}).Where("run_id=?", q.RunID).Count(&existing).Error; e != nil {
			return translateKernelError(e)
		}
		if existing != 0 {
			return kernel.ErrAlreadyExists
		}
		result, e = kernel.DecodeCreationDecision(q.RunID, prior)
		if e != nil {
			return e
		}
		if !result.MatchesSelection(q) {
			return kernel.ErrConflict
		}
		if !fresh {
			return nil
		}
		scoped := &KernelStore{db: tx}
		if e = kernel.ValidateCreationRetry(ctx, q.RunID, q.RetryOf, q.LogicalParentRunID == "", &q.Budget, scoped.Load, scoped.LoadCreationDecision); e != nil {
			return e
		}
		return budget.CloseBeforeEnrollment(ctx, sqlledger.Store{DB: tx.Statement.ConnPool, Lock: tx.Name() == "postgres"}, q.RunID, q.Budget)
	})
	if err != nil {
		return zero, err
	}
	return result, nil
}

func (s *KernelStore) LoadCreationDecision(ctx context.Context, id string) (kernel.RunCreationDecision, error) {
	var row models.KernelRunIdentityRecord
	if err := s.db.WithContext(ctx).Where("run_id=?", id).Take(&row).Error; err != nil {
		return kernel.RunCreationDecision{}, translateKernelError(err)
	}
	if err := validateFrozenIdentity(row); err != nil {
		return kernel.RunCreationDecision{}, err
	}
	return kernel.DecodeCreationDecision(id, row.DecisionJSON)
}
