package sqlite

import (
	"context"
	"fmt"
)

// The native ledger cannot contain an existing live Agent without its
// original Run binding. No historical charge or execution fact is inferred
// or rewritten by OpenExisting or migration.
func validateNativeBudgetBindings(ctx context.Context, q schemaQuery) error {
	var invalid int
	err := q.QueryRowContext(ctx, `
		WITH members AS (
			SELECT b.id AS scope, x.key AS run_id, COALESCE(json_extract(x.value,'$.parentRunID'),'') AS parent
			FROM agent_runtime_budgets b, json_each(b.payload_json,'$.runs') x
		), runs AS (
			SELECT run_id, kind, status,
				COALESCE(json_extract(CAST(run_json AS TEXT),'$.budgetScopeID'),'') AS scope,
				COALESCE(json_extract(CAST(run_json AS TEXT),'$.logicalParentRunID'),'') AS parent
			FROM runtime_runs
		)
		SELECT COUNT(*) FROM (
			SELECT r.run_id FROM runs r JOIN members m ON m.run_id=r.run_id
			WHERE (r.scope<>'' OR (r.kind='agent' AND r.status IN ('running','waiting_input','paused_budget','paused_user')))
			  AND (r.scope<>m.scope OR r.parent<>m.parent)
			UNION ALL
			SELECT r.run_id FROM runs r WHERE r.scope<>''
			 AND NOT EXISTS (SELECT 1 FROM members m WHERE m.run_id=r.run_id AND m.scope=r.scope AND m.parent=r.parent)
		) invalid`).Scan(&invalid)
	if err != nil {
		return err
	}
	if invalid != 0 {
		return fmt.Errorf("%w: %d inconsistent native budget bindings; reconcile with previous writer", ErrUnsupportedSchema, invalid)
	}
	return nil
}
