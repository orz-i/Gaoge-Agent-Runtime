package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
)

// Inject the same deadline into three different post-dispatch operations.
// Only projection happens after the receipt is already durable.
func TestPhysicalModelReceiptFailurePhase(t *testing.T) {
	for _, phase := range []string{"plan", "persist", "project"} {
		t.Run(phase, func(t *testing.T) {
			base := memory.NewStore()
			store := &phaseCommitStore{Store: base, fail: phase == "persist"}
			_, rt, _, provider, clock, start := newSummaryCoreFixture(t, store)
			start.WorkingStateSummary = nil
			store.failLoad = func() bool {
				return phase == "plan" && len(provider.calls()) != 0
			}
			ports := &receiptLifecycleBudgetPorts{frozenReceiptBudgetPorts: &frozenReceiptBudgetPorts{}}
			ports.onProject = func(_ context.Context, l budget.Ledger) error {
				if phase == "project" {
					for _, res := range l.Reservations {
						if res.Status == budget.ReservationSettled {
							return context.DeadlineExceeded
						}
					}
				}
				return nil
			}
			shared, err := NewBoundedBudgetAdapter(rt.BudgetStore(), ports)
			if err != nil {
				t.Fatal(err)
			}
			r, err := NewRunner(Dependencies{Runtime: rt, Model: provider, Clock: clock, BoundedBudget: shared})
			if err != nil {
				t.Fatal(err)
			}
			_, err = r.StartRun(t.Context(), start)
			if !errors.Is(err, ErrModelOutcomeUnknown) || !errors.Is(err, context.DeadlineExceeded) ||
				!strings.Contains(err.Error(), "model receipt "+phase+":") {
				t.Fatalf("wrong phase/classification: %v", err)
			}
			calls := provider.calls()
			if len(calls) != 1 {
				t.Fatalf("physical calls = %d, want 1", len(calls))
			}
			effect, err := rt.LoadEffect(t.Context(), calls[0].InvocationID)
			if err != nil {
				t.Fatal(err)
			}
			want := kernel.EffectPending
			if phase == "project" {
				want = kernel.EffectRecorded
			}
			if effect.Phase != want {
				t.Fatalf("effect = %s, want %s", effect.Phase, want)
			}
		})
	}
}

type phaseCommitStore struct {
	*memory.Store
	fail     bool
	failLoad func() bool
}

func (s *phaseCommitStore) LoadBudget(ctx context.Context, id string) (budget.Ledger, error) {
	if s.failLoad != nil && s.failLoad() {
		return budget.Ledger{}, context.DeadlineExceeded
	}
	return s.Store.LoadBudget(ctx, id)
}

func (s *phaseCommitStore) Commit(ctx context.Context, id string, revision uint64, m kernel.StoreMutation, auth kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	if s.fail {
		for _, event := range m.Events {
			if event.Type == "agent.model_invocation.completed" {
				return kernel.Snapshot{}, false, context.DeadlineExceeded
			}
		}
	}
	return s.Store.Commit(ctx, id, revision, m, auth)
}
