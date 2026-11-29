package postgres

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"gorm.io/gorm"
)

func pgValidateLiveRunOwners(ctx context.Context, tx *gorm.DB, run kernel.Run) ([]string, error) {
	var ids []string
	if _, err := kernel.ValidateLiveRunOwners(ctx, run, func(ctx context.Context, id string) (kernel.Snapshot, error) {
		ids = append(ids, id)
		return (&KernelStore{db: tx}).Load(ctx, id)
	}); err != nil {
		return nil, err
	}
	locked := make(map[string]kernel.Snapshot, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		row, err := lockKernelRun(tx, ids[i])
		if err != nil {
			return nil, err
		}
		snapshot, err := kernelSnapshotFrom(tx, row)
		if err != nil {
			return nil, err
		}
		locked[ids[i]] = snapshot
	}
	return kernel.ValidateLiveRunOwners(ctx, run, func(ctx context.Context, id string) (kernel.Snapshot, error) {
		snapshot, ok := locked[id]
		if !ok {
			return kernel.Snapshot{}, kernel.ErrExecutionConflict
		}
		return snapshot, nil
	})
}
