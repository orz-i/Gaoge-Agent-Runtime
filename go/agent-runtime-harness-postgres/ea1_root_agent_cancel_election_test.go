package harnesspostgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	postgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	postgresdriver "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// A native cancellation has no Host election. Cuts below surround the actual
// Run/accounting transaction and the subsequent Host invocation projection.
type ea1CancelNativeCut struct {
	generationKernelPorts
	phase      string
	armed, hit bool
	commits    atomic.Int32
}

func (s *ea1CancelNativeCut) Commit(ctx context.Context, id string, rev uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	cancel := a.Control != nil && a.Control.Kind == kernel.ControlCancel
	cut := cancel && s.armed && !s.hit && strings.HasPrefix(s.phase, "control-")
	if cut && s.phase == "control-before" {
		s.hit = true
		return kernel.Snapshot{}, false, errRemotePhaseCut
	}
	out, applied, err := s.generationKernelPorts.Commit(ctx, id, rev, m, a)
	if cancel && err == nil {
		s.commits.Add(1)
	}
	if cut && err == nil {
		s.hit = true
		return kernel.Snapshot{}, false, errRemotePhaseCut
	}
	return out, applied, err
}

type ea1CancelProjectionCut struct {
	generationStore
	phase      string
	armed, hit bool
}

func (s *ea1CancelProjectionCut) UpdateInvocation(ctx context.Context, inv harness.Invocation, rev uint64) (harness.Invocation, error) {
	cut := s.armed && !s.hit && inv.Status == harness.InvocationCancelled && strings.HasPrefix(s.phase, "projection-")
	if cut && s.phase == "projection-before" {
		s.hit = true
		return harness.Invocation{}, errRemotePhaseCut
	}
	out, err := s.generationStore.UpdateInvocation(ctx, inv, rev)
	if cut && err == nil {
		s.hit = true
		return harness.Invocation{}, errRemotePhaseCut
	}
	return out, err
}

type ea1CancelModel struct{ calls atomic.Int32 }

func (m *ea1CancelModel) Generate(context.Context, model.Request) (model.Response, error) {
	m.calls.Add(1)
	return model.Response{Content: "prepared frontier", Continue: true, Usage: &model.Usage{InputTokens: 3, OutputTokens: 2}}, nil
}
func (*ea1CancelModel) PlanTokenAdmission(context.Context, model.Request) (model.TokenAdmission, error) {
	return model.TokenAdmission{InputUpperBound: 10, MaxOutputTokens: 10}, nil
}

func TestEA1RootAgentNativeCancellation(t *testing.T) {
	ea1NativeCancelMatrix(t, false)
}
func TestRealPostgresEA1RootAgentNativeCancellation(t *testing.T) {
	ea1NativeCancelMatrix(t, true)
}
func ea1NativeCancelMatrix(t *testing.T, persistent bool) {
	if persistent && strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN")) == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	for _, phase := range []string{"control-before", "control-ack-loss", "projection-before", "projection-ack-loss"} {
		t.Run(phase, func(t *testing.T) {
			var hs generationStore = harness.NewMemoryStore()
			var ks generationKernelPorts = memory.NewStore()
			reopen := func() (generationStore, generationKernelPorts) { return hs, ks }
			if persistent {
				db, dsn := openIsolatedHarnessPostgres(t, os.Getenv("TEST_POSTGRES_DSN"))
				if err := harnesspostgres.Migrate(db); err != nil {
					t.Fatal(err)
				}
				if err := postgres.Migrate(db); err != nil {
					t.Fatal(err)
				}
				store, err := harnesspostgres.New(db)
				if err != nil {
					t.Fatal(err)
				}
				hs, ks = store, postgres.NewKernelStore(db)
				reopen = func() (generationStore, generationKernelPorts) {
					old, err := db.DB()
					if err != nil {
						t.Fatal(err)
					}
					if err = old.Close(); err != nil {
						t.Fatal(err)
					}
					fresh, err := gorm.Open(postgresdriver.Open(dsn), realHarnessPostgresTestConfig())
					if err != nil {
						t.Fatal(err)
					}
					pool, err := fresh.DB()
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = pool.Close() })
					h, err := harnesspostgres.New(fresh)
					if err != nil {
						t.Fatal(err)
					}
					return h, postgres.NewKernelStore(fresh)
				}
			}
			ctx := t.Context()
			physical := &ea1CancelNativeCut{generationKernelPorts: ks, phase: phase}
			host := &ea1CancelProjectionCut{generationStore: hs, phase: phase}
			provider := &ea1CancelModel{}
			build := func(h generationStore, k generationKernelPorts) (*harness.Runner, *kernel.Runtime) {
				rt, e := kernel.New(kernel.Dependencies{Store: k})
				if e != nil {
					t.Fatal(e)
				}
				authority, e := harness.NewBudgetAuthority(harness.BudgetAuthorityDependencies{Runtime: rt, Store: h, Meter: provider, Clock: generationClock{}})
				if e != nil {
					t.Fatal(e)
				}
				bounded, e := authority.Adapter()
				if e != nil {
					t.Fatal(e)
				}
				native, e := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: provider, BoundedBudget: bounded})
				if e != nil {
					t.Fatal(e)
				}
				r, e := harness.NewRunner(harness.Dependencies{Runtime: rt, Agent: native, Store: h, Budget: authority, Clock: generationClock{}})
				if e != nil {
					t.Fatal(e)
				}
				return r, rt
			}
			first, rt := build(host, physical)
			req := harness.StartRequest{
				HostThread: harness.HostRef{Kind: "conversation", ID: "ea1-native-thread"},
				HostTurn:   harness.HostRef{Kind: "conversation_turn", ID: "ea1-native-turn"},
				Actor:      kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}, Thread: kernel.ThreadRef{Kind: "conversation", ID: "ea1-native-thread"}, Goal: "coordinate",
				Config: harness.ConfigSnapshot{SharedBudget: &budget.Limits{MaxTotalTokens: 400, MaxLLMCalls: 8}, AgentSpec: harness.AgentSpec{Model: "fixture", MaxModelOutputTokens: 10}},
			}
			started, err := first.StartAgentTurn(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			root, ok := harness.TopLevelInvocation(started)
			if !ok || started.Turn.Status != harness.TurnRunning {
				t.Fatalf("expected running root: %+v", started.Turn)
			}
			tid, rid := started.Turn.ID, root.ExecutionRefID
			initial, err := rt.Load(ctx, rid)
			if err != nil {
				t.Fatal(err)
			}
			calls := provider.calls.Load()
			coordinator := budget.Coordinator{Store: rt.BudgetStore()}
			// Keep actual settled history, reserve a separate unsent request
			// and prove a genuinely unknown dispatch blocks the entire CAS.
			for _, id := range []string{"unsent", "dispatched"} {
				if _, err = coordinator.Reserve(ctx, tid, budget.Reservation{ID: id, RunID: rid, RequestHash: "original-" + id, Requested: budget.Usage{LLMCalls: 1, InputTokens: 3, OutputTokens: 2, TotalTokens: 5}}, true); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = coordinator.Dispatch(ctx, tid, "dispatched"); err != nil {
				t.Fatal(err)
			}
			unknown, err := rt.BudgetStore().LoadBudget(ctx, tid)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = first.Cancel(ctx, tid, "unknown dispatch"); err == nil {
				t.Fatal("unknown dispatched outcome was cancelled")
			}
			still, err := rt.Load(ctx, rid)
			if err != nil || !reflect.DeepEqual(initial, still) {
				t.Fatalf("unknown dispatch changed original Run: %v", err)
			}
			unchanged, err := rt.BudgetStore().LoadBudget(ctx, tid)
			if err != nil || !reflect.DeepEqual(unknown, unchanged) {
				t.Fatalf("unknown dispatch changed ledger: %v", err)
			}
			if physical.commits.Load() != 0 {
				t.Fatal("unknown dispatch committed control")
			}
			// This fixture is the authoritative external receipt producer;
			// it supplies the original charge, not an inferred cancellation refund.
			before, err := coordinator.Settle(ctx, tid, "dispatched", budget.Usage{LLMCalls: 1, InputTokens: 3, OutputTokens: 2, TotalTokens: 5}, json.RawMessage(`{"original":"received"}`))
			if err != nil {
				t.Fatal(err)
			}
			expected := budget.CloneLedger(before)
			expected.Revision++
			expected.Cancelled = true
			if expected.FinishedRuns == nil {
				expected.FinishedRuns = map[string]bool{}
			}
			expected.FinishedRuns[rid] = true
			for id, v := range expected.Reservations {
				if !v.Dispatched && v.Status != budget.ReservationSettled {
					v.Status = budget.ReservationReleased
					v.Active = false
					expected.Reservations[id] = v
				}
			}
			items, err := hs.ListItems(ctx, tid, 0, 500)
			if err != nil {
				t.Fatal(err)
			}
			physical.armed, host.armed = true, true
			_, err = first.Cancel(ctx, tid, "original protective stop")
			if !physical.hit && !host.hit {
				t.Fatalf("native cut not reached: %v", err)
			}
			if phase == "control-ack-loss" {
				if err != nil {
					t.Fatalf("committed native cancellation missed by original Run read: %v", err)
				}
			} else if !errors.Is(err, errRemotePhaseCut) {
				t.Fatalf("cancellation cut not returned: %v", err)
			}
			afterCut, err := rt.Load(ctx, rid)
			if err != nil {
				t.Fatal(err)
			}
			cutLedger, err := rt.BudgetStore().LoadBudget(ctx, tid)
			if err != nil {
				t.Fatal(err)
			}
			if phase == "control-before" {
				if physical.commits.Load() != 0 || !reflect.DeepEqual(initial, afterCut) || !reflect.DeepEqual(before, cutLedger) {
					t.Fatal("pre-CAS cut changed Run or accounting")
				}
			} else if afterCut.Run.Status != kernel.RunStatusCancelled || physical.commits.Load() != 1 || !reflect.DeepEqual(expected, cutLedger) {
				t.Fatalf("post-CAS cut split Run and ledger: %s", afterCut.Run.Status)
			}
			h, k := reopen()
			// Reconstruct the controller over the same committed authority;
			// in PostgreSQL this closes/reopens the original physical pool.
			freshPhysical := &ea1CancelNativeCut{generationKernelPorts: k}
			fresh, freshRT := build(h, freshPhysical)
			stopped, err := fresh.Cancel(ctx, tid, "recover exact control")
			if err != nil || stopped.Turn.Status != harness.TurnCancelled || provider.calls.Load() != calls {
				t.Fatalf("native recovery: %s %v", stopped.Turn.Status, err)
			}
			if physical.commits.Load()+freshPhysical.commits.Load() != 1 {
				t.Fatal("cancellation committed twice")
			}
			terminal, err := freshRT.Load(ctx, rid)
			if err != nil || terminal.Run.Status != kernel.RunStatusCancelled || terminal.Run.Revision != initial.Run.Revision+1 {
				t.Fatalf("terminal source changed: %v", err)
			}
			finalLedger, err := freshRT.BudgetStore().LoadBudget(ctx, tid)
			if err != nil || !reflect.DeepEqual(expected, finalLedger) {
				t.Fatalf("final ledger differs from the original exactly-once cancellation: expected=%+v actual=%+v err=%v", expected, finalLedger, err)
			}
			owner, err := h.GetInvocation(ctx, root.ID)
			if err != nil || owner.ID != root.ID || owner.TurnID != root.TurnID || owner.ParentItemID != root.ParentItemID || owner.ExecutionRefID != rid || owner.InputHash != root.InputHash || !reflect.DeepEqual(owner.Input, root.Input) || owner.Attempt != root.Attempt || owner.Status != harness.InvocationCancelled {
				t.Fatalf("original owner changed: %v", err)
			}
			for _, item := range items {
				retained, err := h.GetItem(ctx, item.ID)
				if err != nil || retained.Seq != item.Seq || string(retained.Payload) != string(item.Payload) {
					t.Fatalf("original history changed: %s %v", item.ID, err)
				}
			}
			finalItems, err := h.ListItems(ctx, tid, 0, 500)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range finalItems {
				if item.ParentItemID == "harness.cancel.fence" {
					t.Fatal("native cancel minted retired Host election")
				}
			}
			if _, err = fresh.Cancel(ctx, tid, "replay"); err != nil {
				t.Fatal(err)
			}
			replayed, err := freshRT.Load(ctx, rid)
			if err != nil || !reflect.DeepEqual(terminal, replayed) || physical.commits.Load()+freshPhysical.commits.Load() != 1 {
				t.Fatalf("replay changed committed Run: %v", err)
			}
			replayedLedger, err := freshRT.BudgetStore().LoadBudget(ctx, tid)
			if err != nil || !reflect.DeepEqual(finalLedger, replayedLedger) {
				t.Fatalf("replay changed accounting: %v", err)
			}
		})
	}
}
