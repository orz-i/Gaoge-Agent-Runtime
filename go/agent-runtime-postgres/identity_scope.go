package postgres

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/transaction"
	"gorm.io/gorm"
)

// ScopedCreationDecisions reads only indexed identities for the supplied original owner.
// Unattributed negative decisions block the transaction rather than silently authorizing
// erasure. after is the last returned RunID; a short page is the end of the snapshot.
// Callers must hold their writer fence and use the same transaction on every page.
func ScopedCreationDecisions(ctx context.Context, tx *gorm.DB, actor kernel.ActorRef, after string, limit int) ([]kernel.RunCreationDecision, error) {
	if err := transaction.Require(ctx, tx); err != nil {
		return nil, err
	}
	if !validScope(actor.TenantID) || !validScope(actor.ActorID) || limit < 1 || limit > 512 {
		return nil, kernel.ErrInvalidInput
	}
	db := tx.WithContext(ctx).Model(&models.KernelRunIdentityRecord{})
	var unknown bool
	if e := tx.WithContext(ctx).Raw("SELECT EXISTS(SELECT 1 FROM "+models.KernelRunIdentityRecord{}.TableName()+" WHERE owner_state = ?)", "unknown").Scan(&unknown).Error; e != nil {
		return nil, e
	}
	if unknown {
		return nil, kernel.ErrConflict
	}
	var rows []models.KernelRunIdentityRecord
	q := db.Where("owner_state=? AND tenant_id=? AND actor_id=? AND run_id>?", "scoped", actor.TenantID, actor.ActorID, after).Order("run_id").Limit(limit)
	if e := q.Find(&rows).Error; e != nil {
		return nil, e
	}
	out := make([]kernel.RunCreationDecision, 0, len(rows))
	for _, row := range rows {
		d, e := kernel.DecodeCreationDecision(row.RunID, row.DecisionJSON)
		if e != nil || d.Owner.Actor != actor || !d.Owner.Valid() {
			return nil, kernel.ErrConflict
		}
		out = append(out, d)
	}
	return out, nil
}

// verifyPositiveRunIdentities checks both the permanent reservation and the current
// scoped native run, on the caller's transaction. An erased reservation is not a run.
func verifyPositiveRunIdentities(ctx context.Context, tx *gorm.DB, actor kernel.ActorRef, ids []string) error {
	if err := transaction.Require(ctx, tx); err != nil {
		return err
	}
	for len(ids) > 0 {
		n := min(len(ids), 256)
		var count int64
		if e := tx.WithContext(ctx).Table(models.KernelRunIdentityRecord{}.TableName()+" i").
			Joins("JOIN "+models.KernelRunRecord{}.TableName()+" r ON r.run_id=i.run_id").
			Where("i.run_id IN ? AND i.owner_state='positive' AND i.decision_json='' AND i.tenant_id='' AND i.actor_id='' AND r.tenant_id=? AND r.actor_id=?", ids[:n], actor.TenantID, actor.ActorID).Count(&count).Error; e != nil {
			return e
		}
		if count != int64(n) {
			return kernel.ErrConflict
		}
		ids = ids[n:]
	}
	return nil
}
