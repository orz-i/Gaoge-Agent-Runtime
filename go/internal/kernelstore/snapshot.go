package kernelstore

import (
	"encoding/json"
	"fmt"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel/statehistory"
)

// OptionalJSON stores the absent value as an empty column, not JSON null.
func OptionalJSON[T kernel.Checkpoint | kernel.Result](v *T) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

// Snapshot restores only the history prefix selected by this revision.
// The engine transfers ownership of its scanned buffers to the caller.
func Snapshot(run kernel.Run, head int64, state, checkpoint, result []byte,
	read func(int, uint64, int) ([]json.RawMessage, error), selected *statehistory.Manifest) (kernel.Snapshot, error) {
	hot, manifest, err := statehistory.OpenPhysical(state)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	if !manifest.Empty() {
		state, err = statehistory.Restore(hot, manifest, read)
		if err != nil {
			return kernel.Snapshot{}, err
		}
	}
	snapshot := kernel.Snapshot{Run: run, State: state, EventHead: head}
	if len(checkpoint) > 0 {
		if err = json.Unmarshal(checkpoint, &snapshot.Checkpoint); err != nil {
			return kernel.Snapshot{}, fmt.Errorf("checkpoint: %w", err)
		}
	}
	if len(result) > 0 {
		if err = json.Unmarshal(result, &snapshot.Result); err != nil {
			return kernel.Snapshot{}, fmt.Errorf("result: %w", err)
		}
	}
	if selected != nil {
		*selected = manifest
	}
	return snapshot, nil
}
