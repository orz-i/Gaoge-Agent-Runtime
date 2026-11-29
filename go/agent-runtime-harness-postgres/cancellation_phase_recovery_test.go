package harnesspostgres_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

var errCancellationPhaseCut = errors.New("original cancellation durable phase interrupted")

type cancellationPhaseCut struct {
	generationStore
	phase                 string
	armed, hit, blockRead bool
	relations             *runrelation.Registry
	budget                *harness.BudgetAuthority
}

func (s *cancellationPhaseCut) setGenerationRelations(relations *runrelation.Registry) {
	s.relations = relations
}

func (s *cancellationPhaseCut) UpdateTurn(ctx context.Context, turn harness.Turn, revision uint64) (harness.Turn, error) {
	cut := s.armed && !s.hit && turn.Status == harness.TurnCancelled && strings.HasPrefix(s.phase, "projection-")
	if cut && strings.HasSuffix(s.phase, "before") {
		s.hit = true
		return harness.Turn{}, errCancellationPhaseCut
	}
	saved, err := s.generationStore.UpdateTurn(ctx, turn, revision)
	if err == nil && cut {
		s.hit = true
		return harness.Turn{}, errCancellationPhaseCut
	}
	return saved, err
}

// Preserve the real backend's native capabilities while injecting only the
// first terminal control COMMIT. Accounting is part of this transaction.
type generationKernelPorts interface {
	kernel.Store
	budget.LedgerStore
}
type generationControlCut struct {
	generationKernelPorts
	phase *cancellationPhaseCut
}

func (s *cancellationPhaseCut) setGenerationBudget(b *harness.BudgetAuthority) { s.budget = b }
func (s *cancellationPhaseCut) wrapGenerationKernel(k kernel.Store) kernel.Store {
	return &generationControlCut{generationKernelPorts: k.(generationKernelPorts), phase: s}
}
func (s *generationControlCut) Load(ctx context.Context, id string) (kernel.Snapshot, error) {
	if s.phase.blockRead {
		s.phase.blockRead = false
		return kernel.Snapshot{}, errCancellationPhaseCut
	}
	return s.generationKernelPorts.Load(ctx, id)
}

func (s *generationControlCut) Commit(ctx context.Context, id string, revision uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	p := s.phase
	cut := p.armed && !p.hit && strings.HasPrefix(p.phase, "control-") && a.Control != nil && a.Control.Kind == kernel.ControlCancel
	if cut && strings.HasSuffix(p.phase, "before") {
		p.hit = true
		return kernel.Snapshot{}, false, errCancellationPhaseCut
	}
	out, applied, err := s.generationKernelPorts.Commit(ctx, id, revision, m, a)
	if err == nil && cut {
		p.hit, p.blockRead = true, true
		return kernel.Snapshot{}, false, errCancellationPhaseCut
	}
	return out, applied, err
}

func TestNativeRootCancellationReplaysEveryDurablePhase(t *testing.T) {
	for _, backend := range generationBackends {
		for _, replacement := range []bool{false, true} {
			for _, phase := range []string{"control-before", "control-ack-loss", "projection-before", "projection-ack-loss"} {
				name := backend + "/original/" + phase
				if replacement {
					name = backend + "/replacement/" + phase
				}
				t.Run(name, func(t *testing.T) {
					var cut *cancellationPhaseCut
					m := &generationModel{failFirst: replacement, delegateEveryRoot: true}
					r, store, rt, native, request := newGenerationHarnessBackend(t, backend, m, func(base generationStore) generationStore {
						cut = &cancellationPhaseCut{generationStore: base, phase: phase}
						return cut
					})
					started, err := r.StartAgentTurn(t.Context(), request)
					if replacement {
						if started.Turn.Status != harness.TurnFailed {
							t.Fatalf("known original failure: %+v %v", started.Turn, err)
						}
						root, _ := harness.TopLevelInvocation(started)
						started, err = r.RetryInvocation(t.Context(), root.ID)
					}
					if err != nil || started.Turn.Status != harness.TurnRunning || len(started.Subtasks) != 1 {
						t.Fatalf("native returned-root fixture: %+v %v", started.Turn, err)
					}
					before, err := store.ListItems(t.Context(), started.Turn.ID, 0, 500)
					if err != nil {
						t.Fatal(err)
					}
					calls := m.calls
					cut.armed = true
					if _, err = r.Cancel(t.Context(), started.Turn.ID, "original elected cancellation"); !errors.Is(err, errCancellationPhaseCut) || !cut.hit {
						t.Fatalf("phase not exercised: hit=%t err=%v", cut.hit, err)
					}
					// Reconstruct the Harness/controller over the persisted original
					// route and Store. No remembered phase or fresh intent is used.
					shared := cut.budget
					route, err := handoff.New(handoff.Config{Local: native, PrepareLocal: true})
					if err != nil {
						t.Fatal(err)
					}
					fresh, err := harness.NewRunner(harness.Dependencies{Runtime: rt, Agent: native, Store: store, Budget: shared, Handoffs: route, Relations: cut.relations, Clock: generationClock{}})
					if err != nil {
						t.Fatal(err)
					}
					stopped, err := fresh.Cancel(t.Context(), started.Turn.ID, "resume exact cancellation")
					if err != nil || stopped.Turn.Status != harness.TurnCancelled || m.calls != calls {
						t.Fatalf("original cancellation did not recover without Model effects: status=%s calls=%d->%d err=%v", stopped.Turn.Status, calls, m.calls, err)
					}
					root, ok := harness.TopLevelInvocation(stopped)
					if !ok || root.Status != harness.InvocationCancelled || len(stopped.Subtasks) != 1 ||
						stopped.Subtasks[0].Status != string(handoff.StatusCancelled) {
						t.Fatalf("original native cancellation did not repair both projections: %+v", stopped)
					}
					current, err := rt.Load(t.Context(), root.ExecutionRefID)
					if err != nil || current.Run.Status != kernel.RunStatusCancelled || current.Run.Frontier != "" {
						t.Fatalf("Host projected cancellation without a terminal original Run: %+v %v", current.Run, err)
					}
					ledger, err := rt.BudgetStore().LoadBudget(t.Context(), current.Run.BudgetScopeID)
					if err != nil || !ledger.RunCancelled(current.Run.ID) {
						t.Fatalf("native terminal control lost the original budget decision: %v", err)
					}
					for _, original := range before {
						retained, err := store.GetItem(t.Context(), original.ID)
						if err != nil || retained.Seq != original.Seq || string(retained.Payload) != string(original.Payload) {
							t.Fatalf("original accounting/effect history changed: %s %v", original.ID, err)
						}
					}
				})
			}
		}
	}
}

func TestRootPhaseRecoveryReconstructsNativeController(t *testing.T) {
	for _, backend := range generationBackends {
		t.Run(backend, func(t *testing.T) {
			var cut *cancellationPhaseCut
			r, store, rt, native, request := newGenerationHarnessBackend(t, backend, &generationModel{}, func(base generationStore) generationStore {
				cut = &cancellationPhaseCut{generationStore: base, phase: "control-ack-loss"}
				return cut
			})
			started, err := r.StartAgentTurn(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			cut.armed = true
			if _, err = r.Cancel(t.Context(), started.Turn.ID, "original intent"); !errors.Is(err, errCancellationPhaseCut) {
				t.Fatal(err)
			}
			route, err := handoff.New(handoff.Config{Local: native, PrepareLocal: true})
			if err != nil {
				t.Fatal(err)
			}
			fresh, err := harness.NewRunner(harness.Dependencies{Runtime: rt, Agent: native, Store: store, Handoffs: route, Relations: cut.relations, Budget: cut.budget})
			if err != nil {
				t.Fatal(err)
			}
			if out, e := fresh.Cancel(t.Context(), started.Turn.ID, "resume original native intent"); e != nil || out.Turn.Status != harness.TurnCancelled {
				t.Fatalf("reconstructed native controller failed: status=%s err=%v", out.Turn.Status, e)
			}
			root, _ := harness.TopLevelInvocation(started)
			childID := started.Subtasks[0].RunID
			parent, pe := rt.Load(t.Context(), root.ExecutionRefID)
			child, ce := rt.Load(t.Context(), childID)
			if pe != nil || ce != nil || (parent.Run.Status != kernel.RunStatusCancelled || child.Run.Status != kernel.RunStatusCancelled) {
				t.Fatalf("lost ACK did not retain original native control fact: parent=%s child=%s %v %v", parent.Run.Status, child.Run.Status, pe, ce)
			}
			if out, e := r.Cancel(t.Context(), started.Turn.ID, "resume original native control"); e != nil || out.Turn.Status != harness.TurnCancelled {
				t.Fatalf("native control could not recover: %s %v", out.Turn.Status, e)
			}
		})
	}
}
