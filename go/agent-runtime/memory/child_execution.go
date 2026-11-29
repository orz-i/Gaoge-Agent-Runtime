package memory

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func (store *Store) validateLiveRunOwners(ctx context.Context, run kernel.Run) error {
	return kernel.ValidateLiveRunOwners(ctx, run, func(_ context.Context, id string) (kernel.Snapshot, error) {
		return store.snapshotLocked(id)
	})
}
