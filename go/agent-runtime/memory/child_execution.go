package memory

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func (store *Store) validateLiveRunOwners(ctx context.Context, run kernel.Run) ([]string, error) {
	return kernel.ValidateLiveRunOwners(ctx, run, func(_ context.Context, id string) (kernel.Snapshot, error) {
		parent, readErr := store.snapshotLocked(id)
		if readErr != nil {
			return kernel.Snapshot{}, readErr
		}
		return parent, nil
	})
}
