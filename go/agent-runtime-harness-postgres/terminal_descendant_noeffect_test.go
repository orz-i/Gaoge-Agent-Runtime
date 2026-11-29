package harnesspostgres_test

import (
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// Name retained: Host no-effect receipts no longer authorize terminal/retry.
// The positive parent/child lifecycle now uses original native cancellation.
func TestOriginalNoEffectParentAndChildAllowLegitimateRetryAcrossStores(t *testing.T) {
	for _, backend := range generationBackends {
		t.Run(backend, func(t *testing.T) {
			r, store, rt, _, req := newGenerationHarnessBackend(t, backend, &generationModel{delegateEveryRoot: true})
			first, err := r.StartAgentTurn(t.Context(), req)
			if err != nil || first.Turn.Status != harness.TurnRunning || len(first.Subtasks) != 1 {
				t.Fatalf("native parent/child: %+v %v", first.Turn, err)
			}
			root, ok := harness.TopLevelInvocation(first)
			if !ok {
				t.Fatal("missing root")
			}
			if _, err := store.RetryInvocation(t.Context(), root.ID, root.Revision, "unproven-next-run", root.UpdatedAt); err == nil {
				t.Fatal("live original root allowed retry")
			}
			stopped, err := r.Cancel(t.Context(), first.Turn.ID, "close original parent and child")
			if err != nil || stopped.Turn.Status != harness.TurnCancelled {
				t.Fatalf("native terminal projection: %+v %v", stopped.Turn, err)
			}
			for _, id := range []string{root.ExecutionRefID, first.Subtasks[0].RunID} {
				original, err := rt.Load(t.Context(), id)
				if err != nil || original.Run.Status != kernel.RunStatusCancelled {
					t.Fatalf("original native terminal %s: %+v %v", id, original.Run, err)
				}
			}
			next, err := r.RetryInvocation(t.Context(), root.ID)
			retried, ok := harness.TopLevelInvocation(next)
			if err != nil || !ok || retried.Attempt != 2 || retried.ExecutionRefID == root.ExecutionRefID || next.Turn.Status != harness.TurnRunning || len(next.Subtasks) != 2 {
				t.Fatalf("verified native retry: %+v %v", next.Turn, err)
			}
		})
	}
}
