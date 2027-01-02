package harness

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type heldToolRecoveryFault struct {
	*memory.Store
	cut   error
	fired bool
	after bool
}

func (s *heldToolRecoveryFault) Commit(commitCtx context.Context, commitID string, commitRev uint64, commitMutation kernel.StoreMutation, commitAuth kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	if commitAuth.ReceiptOnly() {
		for _, ev := range commitMutation.Events {
			if ev.Type == "tool.receipt_recovered" && !s.fired {
				s.fired = true
				if s.after {
					if _, _, e := s.Store.Commit(commitCtx, commitID, commitRev, commitMutation, commitAuth); e != nil {
						return kernel.Snapshot{}, false, e
					}
				}
				return kernel.Snapshot{}, false, s.cut
			}
		}
		return s.Store.Commit(commitCtx, commitID, commitRev, commitMutation, commitAuth)
	}
	return s.Store.Commit(commitCtx, commitID, commitRev, commitMutation, commitAuth)
}

type heldToolRecoveryModel struct{ requests []model.Request }

func (m *heldToolRecoveryModel) Generate(_ context.Context, q model.Request) (model.Response, error) {
	m.requests = append(m.requests, model.CloneRequest(q))
	if len(m.requests) == 1 {
		return model.Response{ToolCalls: []tools.Call{{ID: "held-call", ToolKey: "local.read", Arguments: json.RawMessage("{}")}}}, nil
	}
	return model.Response{Content: "done"}, nil
}

// Actual Harness Budget ports and native Agent recovery use one original-byte
// settlement codec. A lost ACK after the atomic receipt/ledger CAS retains the
// exact staged receipt; the Host verifier cannot overwrite it.
func TestVerifiedToolOutcomeSettlementIsIdempotentAndFrozen(t *testing.T) {
	for _, kind := range []string{"child_terminal", "scheduled", "pending"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			_, shared, _ := hostedBudgetFixture(t, budget.Limits{MaxToolCalls: 2})
			base := memory.NewStore()
			fault := &heldToolRecoveryFault{Store: base, cut: errors.New("after native receipt/ledger CAS ACK lost"), after: true}
			m := &heldToolRecoveryModel{}
			physical, lookups := 0, 0
			const original = `{ "answer": "<>&" }`
			const changed = `{"answer":"<>&"}`
			raw := original
			registry, err := tools.NewRegistry([]tools.Registration{{Definition: tools.Definition{Key: "local.read", Name: "read", InputSchema: json.RawMessage(`{"type":"object"}`)}, Handler: tools.HandlerFunc(func(_ context.Context, q tools.ExecutionRequest) (tools.ExecutionResult, error) {
				physical++
				result := tools.ExecutionResult{Content: json.RawMessage("{}"), Receipt: tools.Receipt{ExecutionID: q.Call.ID, Disposition: "pending"}}
				switch kind {
				case "child_terminal":
					result.Pending = &tools.PendingExecution{Kind: tools.PendingChildTerminal, OperationID: q.Call.ID, ChildRunID: "completed-child"}
				case "scheduled":
					result.Pending = &tools.PendingExecution{Kind: tools.PendingScheduled}
				}
				return result, nil
			})}})
			if err != nil {
				t.Fatal(err)
			}
			makeRunner := func(s kernel.Store, withBudget bool) *agent.Runner {
				t.Helper()
				rt, e := kernel.New(kernel.Dependencies{Store: s})
				if e != nil {
					t.Fatal(e)
				}
				verifier := agent.ToolOutcomeVerifierFunc(func(_ context.Context, q tools.ExecutionRequest) (tools.ExecutionResult, error) {
					lookups++
					if q.RunID != "hosted-run" || q.Call.ID != "held-call" || string(q.Call.Arguments) != "{}" {
						t.Fatal("wrong original call", q)
					}
					return tools.ExecutionResult{Content: json.RawMessage(raw), Receipt: tools.Receipt{ExecutionID: q.Call.ID, Disposition: "committed"}}, nil
				})
				deps := agent.Dependencies{Runtime: rt, Model: m, Catalog: registry, Executor: registry, ToolOutcomeVerifier: verifier}
				if withBudget {
					deps.BoundedBudget = mustBudgetAdapter(t, bindHostedBudgetAuthority(t, rt, shared))
				}
				r, e := agent.NewRunner(deps)
				if e != nil {
					t.Fatal(e)
				}
				return r
			}
			r := makeRunner(fault, true)
			started, e := r.StartRun(ctx, agent.StartRequest{MaxModelOutputTokens: 128, ID: "hosted-run", RequestID: "req", Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "user"}, Thread: kernel.ThreadRef{Kind: "test", ID: "thread"}, Goal: "read", ToolKeys: []string{"local.read"}})
			if e != nil || started.Run.Status != kernel.RunStatusRunning || physical != 1 || len(m.requests) != 1 {
				t.Fatal("original held call not reached", e, started.Run.Status, physical)
			}
			pending, e := base.LoadEffect(ctx, started.Run.Frontier)
			if e != nil || pending.ID != budget.ToolReservationID("hosted-run", "held-call") || pending.Phase != kernel.EffectPending || len(pending.Outcome) != 0 {
				t.Fatalf("missing original pending Tool: %+v %v", pending, e)
			}
			if _, e = r.ReconcileToolOutcome(ctx, started.Run.ID, started.Run.Revision, "foreign-call"); !errors.Is(e, agent.ErrToolReceiptMismatch) || lookups != 0 {
				t.Fatal("wrong call reached verifier", e, lookups)
			}
			_, e = r.ReconcileToolOutcome(ctx, started.Run.ID, started.Run.Revision, "held-call")
			if e != nil || !fault.fired || lookups != 1 {
				t.Fatal("injected recovery cut not reached", e, lookups)
			}
			saved, e := base.LoadBudget(ctx, "hosted-budget-turn")
			if e != nil {
				t.Fatal(e)
			}
			held := saved.Reservations[budget.ToolReservationID("hosted-run", "held-call")]
			if held.Status != budget.ReservationSettled || saved.View("").Usage.ToolCalls != 1 || saved.View("").Reserved.ToolCalls != 0 {
				t.Fatal("first receipt not durable", held)
			}
			recorded, e := base.LoadEffect(ctx, pending.ID)
			if e != nil || recorded.Phase != kernel.EffectRecorded || len(recorded.Outcome) == 0 || len(held.Receipt) != 0 {
				t.Fatalf("settlement failed to retain a single Tool receipt: %+v %v", recorded, e)
			}
			staged, e := base.Load(ctx, started.Run.ID)
			if e != nil || staged.Run.Revision != started.Run.Revision+1 {
				t.Fatal("native receipt not atomically committed", e)
			}
			if _, e = makeRunner(base, false).Resume(ctx, staged.Run.ID, staged.Run.Revision); e == nil || lookups != 1 {
				t.Fatal("replacement removed original accounting owner", e, lookups)
			}
			raw = changed
			r = makeRunner(base, true)
			if _, e = r.ReconcileToolOutcome(ctx, started.Run.ID, started.Run.Revision, "held-call"); !errors.Is(e, kernel.ErrConflict) || lookups != 1 {
				t.Fatal("stale recovery could overwrite original", e, lookups)
			}
			final, e := r.Resume(ctx, staged.Run.ID, staged.Run.Revision)
			if e != nil || final.Run.Status != kernel.RunStatusCompleted || len(m.requests) != 2 || physical != 1 || lookups != 1 {
				t.Fatal("unexpected consumption", e, final.Run.Status, len(m.requests), physical)
			}
			seen := false
			for _, msg := range m.requests[1].Messages {
				if msg.Role == model.RoleTool && msg.ToolCallID == "held-call" {
					seen = true
					if model.TextValue(msg.Content) != original {
						t.Fatal("wrong model-facing original bytes", model.TextValue(msg.Content))
					}
				}
			}
			if !seen {
				t.Fatal("missing original Tool receipt")
			}
			after, e := base.LoadBudget(ctx, "hosted-budget-turn")
			if e != nil || after.View("").Usage.ToolCalls != 1 || after.View("").Reserved.ToolCalls != 0 || string(after.Reservations[budget.ToolReservationID("hosted-run", "held-call")].Receipt) != string(held.Receipt) {
				t.Fatal("replay rewrote receipt or charged twice", e, after.View(""))
			}
			consumed, e := base.LoadEffect(ctx, pending.ID)
			if e != nil || consumed.Phase != kernel.EffectConsumed || string(consumed.Outcome) != string(recorded.Outcome) {
				t.Fatalf("consumption changed exact original Tool outcome: %+v %v", consumed, e)
			}
		})
	}
}
