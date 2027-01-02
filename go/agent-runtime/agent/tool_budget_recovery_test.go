package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type receiptBudgetPorts struct {
	BoundedBudgetPorts
	scope string
}

func (p *receiptBudgetPorts) ResolveScope(context.Context, string) (BoundedBudgetScope, error) {
	return BoundedBudgetScope{LedgerID: p.scope}, nil
}
func (*receiptBudgetPorts) Project(context.Context, budget.Ledger) error { return nil }

// Seed the original dispatched operation in the native Run transaction.
func originalHeldFixture(t *testing.T) (*memory.Store, *kernel.Runtime, kernel.Snapshot, *BoundedBudgetAdapter, tools.ExecutionRequest) {
	t.Helper()
	ctx := t.Context()
	store := memory.NewStore()
	rt, e := kernel.New(kernel.Dependencies{Store: store})
	if e != nil {
		t.Fatal(e)
	}
	a, e := NewBoundedBudgetAdapter(store, &receiptBudgetPorts{scope: "turn"})
	if e != nil {
		t.Fatal(e)
	}
	run, e := rt.Create(ctx, kernel.CreateRequest{ID: "run", Kind: "fixture", ExecutionRequired: true, Actor: kernel.ActorRef{TenantID: "t", ActorID: "a"}, Thread: kernel.ThreadRef{Kind: "test", ID: "thread"}, Goal: "original receipt", State: []byte(`{}`), Budget: &budget.RunEnrollment{ScopeID: "turn", Limits: budget.Limits{MaxToolCalls: 2}}})
	if e != nil {
		t.Fatal(e)
	}
	lease, e := rt.AcquireExecution(ctx, kernel.ExecutionAcquireRequest{RunID: run.Run.ID, OwnerID: "fixture", LeaseDuration: time.Minute})
	if e != nil {
		t.Fatal(e)
	}
	rt, e = rt.WithExecution(lease)
	if e != nil {
		t.Fatal(e)
	}
	q := tools.ExecutionRequest{RunID: "run", Call: tools.Call{ID: "call", ToolKey: "read", Arguments: []byte("{}")}}
	l, e := store.LoadBudget(ctx, "turn")
	if e != nil {
		t.Fatal(e)
	}
	plan, e := budget.PlanDispatch(ctx, l, originalToolReservation(q), true)
	if e != nil {
		t.Fatal(e)
	}
	run, e = rt.Apply(ctx, run.Run.ID, run.Run.Revision, kernel.Mutation{Status: kernel.RunStatusRunning, State: run.State, Ledger: plan})
	if e != nil {
		t.Fatal(e)
	}
	return store, rt, run, a, q
}

type unacknowledgedToolLedger struct {
	*memory.Store
	fail error
}

func (s *unacknowledgedToolLedger) Commit(ctx context.Context, id string, rev uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	for _, e := range m.Events {
		if e.Type == "tool.receipt_recovered" && m.Ledger != nil {
			return kernel.Snapshot{}, false, s.fail
		}
	}
	return s.Store.Commit(ctx, id, rev, m, a)
}

type toolAccountingPorts struct {
	fail error
}

func (p toolAccountingPorts) ResolveScope(_ context.Context, run string) (BoundedBudgetScope, error) {
	return BoundedBudgetScope{LedgerID: "turn", Limits: budget.Limits{MaxToolCalls: 2}, Runs: []BoundedBudgetRunBinding{{RunID: run}}}, nil
}
func (p toolAccountingPorts) Project(_ context.Context, ledger budget.Ledger) error {
	for _, res := range ledger.Reservations {
		if res.Status == budget.ReservationSettled && res.Requested.ToolCalls != 0 {
			return p.fail
		}
	}
	return nil
}
func (p toolAccountingPorts) PlanModel(_ context.Context, l budget.Ledger, r model.Request) (model.Request, budget.Reservation, error) {
	return p.PreviewModel(l, r)
}
func (toolAccountingPorts) PreviewModel(_ budget.Ledger, r model.Request) (model.Request, budget.Reservation, error) {
	hash, err := model.PhysicalRequestHash(r)
	return r, budget.Reservation{ID: "model:" + r.InvocationID, RunID: r.RunID, RequestHash: hash, Requested: budget.Usage{LLMCalls: 1}}, err
}
func (toolAccountingPorts) ToolReservationActive(plugin.ToolInvocation) bool { return true }
func TestToolRejectionCannotAdvanceWithoutAccountingAcknowledgement(t *testing.T) {
	for _, cut := range []string{"settle", "project"} {
		t.Run(cut, func(t *testing.T) {
			failure := errors.New("accounting not acknowledged")
			backing := memory.NewStore()
			var store interface {
				kernel.Store
				budget.LedgerStore
			} = backing
			ports := toolAccountingPorts{}
			if cut == "settle" {
				store = &unacknowledgedToolLedger{backing, failure}
			} else {
				ports.fail = failure
			}
			a, err := NewBoundedBudgetAdapter(store, ports)
			if err != nil {
				t.Fatal(err)
			}

			rt, err := kernel.New(kernel.Dependencies{Store: store})
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			registry, err := tools.NewRegistry([]tools.Registration{{Definition: tools.Definition{Key: "read", Name: "read", InputSchema: []byte(`{"type":"object"}`)}, Handler: tools.HandlerFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
				count++
				return tools.RecoverableNoEffectResult(request.Call.ID, tools.NewRecoverableCallErrorAllowCompletion("tool.unavailable", "unavailable", nil))
			})}})
			if err != nil {
				t.Fatal(err)
			}
			provider := &permitUnsentModel{}
			runner, err := NewRunner(Dependencies{Runtime: rt, Model: provider, Catalog: registry, Executor: registry, BoundedBudget: a})
			if err != nil {
				t.Fatal(err)
			}
			result, err := runner.StartRun(t.Context(), StartRequest{MaxModelOutputTokens: 128, ID: "run", Goal: "read", Actor: kernel.ActorRef{TenantID: "t", ActorID: "a"}, Thread: kernel.ThreadRef{Kind: "test", ID: "thread"}, ToolKeys: []string{"read"}})
			if !errors.Is(err, failure) || (cut == "settle" && !errors.Is(err, ErrToolOutcomeUnknown)) || count != 1 || provider.calls.Load() != 1 || result.Run.Status == kernel.RunStatusCompleted {
				t.Fatalf("unqualified refusal advanced Run: %v count=%d model=%d status=%s", err, count, provider.calls.Load(), result.Run.Status)
			}
			saved, e := backing.LoadBudget(t.Context(), "turn")
			if e != nil {
				t.Fatal(e)
			}
			res := saved.Reservations[budget.ToolReservationID("run", "permit-call")]
			if !res.Dispatched || (cut == "settle" && res.Status != budget.ReservationHeld) || (cut == "project" && res.Status != budget.ReservationSettled) {
				t.Fatalf("original reservation changed: %+v", res)
			}
		})
	}
}

func TestNativeToolAccountingUsesOriginalDispatchedReservation(t *testing.T) {
	ctx := t.Context()
	store, rt, s, adapter, q := originalHeldFixture(t)
	if _, err := adapter.planToolReturn(ctx, "other", q, true); err == nil {
		t.Fatal("foreign ledger accepted")
	}
	other := q
	other.Call.Arguments = []byte(`{"other":true}`)
	if _, err := adapter.planToolReturn(ctx, "turn", other, true); !errors.Is(err, ErrToolReceiptMismatch) {
		t.Fatal("changed original request accepted", err)
	}
	plan, err := adapter.planToolReturn(ctx, "turn", q, true)
	if err != nil || plan == nil {
		t.Fatal("original settlement plan", err)
	}
	before, err := store.LoadBudget(ctx, "turn")
	if err != nil || before.View(q.RunID).Usage.ToolCalls != 0 {
		t.Fatal("plan mutated accounting", err)
	}
	if _, err = rt.Apply(ctx, s.Run.ID, s.Run.Revision, kernel.Mutation{Status: kernel.RunStatusRunning, State: s.State, Ledger: plan}); err != nil {
		t.Fatal(err)
	}
	if _, err = adapter.planToolReturn(ctx, "turn", q, true); !errors.Is(err, ErrToolReceiptMismatch) {
		t.Fatal("replayed settlement was admitted", err)
	}
	after, err := store.LoadBudget(ctx, "turn")
	reservation := after.Reservations[originalToolReservation(q).ID]
	if err != nil || after.View(q.RunID).Usage.ToolCalls != 1 || len(reservation.Receipt) != 0 {
		t.Fatalf("expected one charge and native Effect ownership of receipt: %+v %v", reservation, err)
	}
}
