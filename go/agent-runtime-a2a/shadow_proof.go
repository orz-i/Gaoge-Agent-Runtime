package a2a

import (
	"context"
	"encoding/json"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// A Shadow is ordinary writable Kernel state, not a remotely authenticated
// receipt. The Host supplies a stable, private signing key across process
// restarts; it MUST NOT be exposed to other Features or stored in the Kernel.
// Every first-party remote observation seals the entire resulting state,
// terminal result and original Run identity. A same-ID Kernel twin cannot
// substitute a fabricated Task ID or a terminal status without that proof.
const shadowProofDomain = "a2a.shadow.lifecycle.v1"

func (s *shadowState) SetRemoteProof(proof string) { s.Proof = proof }

// Only first-party ShadowRunner transitions may create new attested snapshots.
// The MAC is computed for the *next* atomic Kernel revision. The proof is never
// a mutable identity claim supplied by a remote response or a generic Feature.
func (runner *ShadowRunner) applyAttested(
	ctx context.Context, snapshot kernel.Snapshot, state shadowState, mutation kernel.Mutation,
	start ...json.RawMessage,
) (kernel.Snapshot, error) {
	if runner == nil || len(runner.attestationKey) < 32 || snapshot.Run.Kind != RunKind {
		return kernel.Snapshot{}, ErrRemoteBindingChanged
	}
	return handoff.ApplyRemoteShadow(ctx, runner.runtime, runner.attestationKey, shadowProofDomain, snapshot, &state, mutation, start...)
}
