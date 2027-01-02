package harnesspostgres_test

import (
	"context"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/internal/harnessstore"
	"gorm.io/gorm"
)

// Seed a historical terminal row only for replay and crash recovery fixtures.
func terminalInvocationFixture(
	ctx context.Context, store *harnesspostgres.Store, db *gorm.DB, value harness.Invocation, expected uint64,
) (harness.Invocation, error) {
	if store == nil || expected == 0 {
		return harness.Invocation{}, harness.ErrInvalidRequest
	}
	record, err := harnessstore.InvocationToRecord(value)
	if err != nil {
		return harness.Invocation{}, err
	}
	result := db.WithContext(ctx).Model(&harnessstore.InvocationRecord{}).
		Where("id = ? AND revision = ? AND turn_id = ? AND execution_ref_id = ? AND attempt = ?",
			value.ID, expected, value.TurnID, value.ExecutionRefID, value.Attempt).
		Updates(map[string]any{
			"status": string(value.Status), "revision": expected + 1,
			"error_code": record.ErrorCode, "error_detail": record.ErrorDetail,
			"output_refs_json": record.OutputRefsJSON, "updated_at": record.UpdatedAt,
		})
	if result.Error != nil {
		return harness.Invocation{}, result.Error
	}
	if result.RowsAffected != 1 {
		return harness.Invocation{}, harness.ErrConflict
	}
	return store.GetInvocation(ctx, value.ID)
}

// terminalTurnFixture deliberately inserts historical terminal
// state outside the ordinary authority CAS in test-only fixtures.
// This is a privileged crash/recovery setup, not an original authorization.
func terminalTurnFixture(
	ctx context.Context, store *harnesspostgres.Store, db *gorm.DB, value harness.Turn, expected uint64,
) (harness.Turn, error) {
	if store == nil || expected == 0 {
		return harness.Turn{}, harness.ErrInvalidRequest
	}
	result := db.WithContext(ctx).Model(&harnessstore.TurnRecord{}).
		Where("id = ? AND revision = ? AND session_id = ?", value.ID, expected, value.SessionID).
		Updates(map[string]any{
			"status": string(value.Status), "revision": expected + 1,
			"error_code": value.ErrorCode, "error_detail": value.ErrorDetail,
			"updated_at": value.UpdatedAt,
		})
	if result.Error != nil {
		return harness.Turn{}, result.Error
	}
	if result.RowsAffected != 1 {
		return harness.Turn{}, harness.ErrConflict
	}
	return store.GetTurn(ctx, value.ID)
}
