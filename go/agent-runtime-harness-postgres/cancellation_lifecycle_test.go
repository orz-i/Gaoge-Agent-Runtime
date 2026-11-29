package harnesspostgres_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

type protocolFixture struct {
	r           *harness.Runner
	store       generationStore
	runtime     *kernel.Runtime
	agent       *agent.Runner
	relations   *runrelation.Registry
	started     harness.Snapshot
	root, child harness.Invocation
}

func newProtocolFixture(t *testing.T, backend string, cut *protocolCut) protocolFixture {
	t.Helper()
	if cut == nil {
		cut = &protocolCut{}
	}
	r, s, rt, a, req := newGenerationHarnessBackend(t, backend, &generationModel{}, func(base generationStore) generationStore { cut.generationStore = base; return cut })
	started, err := r.StartAgentTurn(t.Context(), req)
	if err != nil || len(started.Subtasks) != 1 {
		t.Fatalf("protocol fixture: %+v %v", started.Turn, err)
	}
	root, _ := harness.TopLevelInvocation(started)
	child, err := s.GetInvocationByExecutionRefID(t.Context(), started.Subtasks[0].RunID)
	if err != nil {
		t.Fatal(err)
	}
	return protocolFixture{r: r, store: s, runtime: rt, agent: a, relations: cut.relations, started: started, root: root, child: child}
}

func (f protocolFixture) controller(t *testing.T) *harness.Runner {
	t.Helper()
	route, err := handoff.New(handoff.Config{Local: f.agent, PrepareLocal: true})
	if err != nil {
		t.Fatal(err)
	}
	r, err := harness.NewRunner(harness.Dependencies{Runtime: f.runtime, Agent: f.agent, Store: f.store, Handoffs: route, Relations: f.relations, Budget: f.budget(t), Clock: generationClock{}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (f protocolFixture) budget(t *testing.T) *harness.BudgetAuthority {
	t.Helper()
	if cut, ok := f.store.(*protocolCut); ok {
		return cut.budget
	}
	t.Fatal("missing original budget composition")
	return nil
}

func protocolItems(t *testing.T, s generationStore, turn string) []harness.Item {
	t.Helper()
	items, err := s.ListItems(t.Context(), turn, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// Faults interrupt the original native transaction or a product projection.
// No custom Canceller or Host execution receipt is composed by these tests.
type protocolCut struct {
	generationStore
	relations                                                                *runrelation.Registry
	budget                                                                   *harness.BudgetAuthority
	phase, runID                                                             string
	armed, hit, stopStart, startHit, stopRoot, stopInvocation, invocationHit bool
}

func (s *protocolCut) setGenerationRelations(r *runrelation.Registry) { s.relations = r }
func (s *protocolCut) setGenerationBudget(b *harness.BudgetAuthority) { s.budget = b }
func (s *protocolCut) CreateInvocation(ctx context.Context, inv harness.Invocation) (harness.Invocation, bool, error) {
	if s.stopInvocation && !s.invocationHit && inv.ParentItemID != "" {
		s.invocationHit, s.runID = true, inv.ExecutionRefID
		return harness.Invocation{}, false, errCancellationPhaseCut
	}
	return s.generationStore.CreateInvocation(ctx, inv)
}
func (s *protocolCut) AppendItem(ctx context.Context, item harness.Item) (harness.Item, bool, error) {
	var task harness.Subtask
	if item.Kind == harness.ItemSubtask {
		_ = json.Unmarshal(item.Payload, &task)
	}
	cut := s.armed && !s.hit && (item.Kind == harness.ItemBudget && strings.HasPrefix(s.phase, "projection-") ||
		task.CancelStatus == "requested" && strings.HasPrefix(s.phase, "requested-") ||
		task.CancelStatus == "confirmed" && strings.HasPrefix(s.phase, "confirmed-"))
	if cut && strings.HasSuffix(s.phase, "before") {
		s.hit = true
		return harness.Item{}, false, errCancellationPhaseCut
	}
	saved, fresh, err := s.generationStore.AppendItem(ctx, item)
	if err == nil && !s.startHit && item.Kind == harness.ItemAgentInvocation && item.Status == harness.ItemStarted &&
		(s.stopStart && item.ParentItemID != "" || s.stopRoot && item.ParentItemID == "") {
		s.startHit, s.runID = true, item.RunID
		return harness.Item{}, false, errCancellationPhaseCut
	}
	if cut && err == nil {
		s.hit = true
		return harness.Item{}, false, errCancellationPhaseCut
	}
	return saved, fresh, err
}

type protocolCreationCut struct {
	generationKernelPorts
	protocol *protocolCut
}

func (s *protocolCut) wrapGenerationKernel(k kernel.Store) kernel.Store {
	return &protocolCreationCut{generationKernelPorts: k.(generationKernelPorts), protocol: s}
}
func (s *protocolCreationCut) DecideBeforeCreate(ctx context.Context, q kernel.RunCreationDecision) (kernel.RunCreationDecision, error) {
	p := s.protocol
	cut := p.armed && !p.hit && strings.HasPrefix(p.phase, "creation-") && q.RunID == p.runID && q.Status == kernel.RunStatusCancelled
	if cut && strings.HasSuffix(p.phase, "before") {
		p.hit = true
		return kernel.RunCreationDecision{}, errCancellationPhaseCut
	}
	out, err := s.generationKernelPorts.DecideBeforeCreate(ctx, q)
	if err == nil && cut {
		p.hit = true
		return kernel.RunCreationDecision{}, errCancellationPhaseCut
	}
	return out, err
}
func (s *protocolCut) UpdateTurn(ctx context.Context, turn harness.Turn, revision uint64) (harness.Turn, error) {
	cut := s.armed && !s.hit && strings.HasPrefix(s.phase, "atomic-") && turn.Status == harness.TurnCancelled
	if cut && strings.HasSuffix(s.phase, "before") {
		s.hit = true
		return harness.Turn{}, errCancellationPhaseCut
	}
	out, err := s.generationStore.UpdateTurn(ctx, turn, revision)
	if cut && err == nil {
		s.hit = true
		return harness.Turn{}, errCancellationPhaseCut
	}
	return out, err
}

func TestCancellationProtocolWaitingNoDispatchAllDurableCuts(t *testing.T) {
	for _, backend := range generationBackends {
		for _, phase := range []string{"none", "requested-before", "requested-ack-loss", "creation-before", "creation-ack-loss", "confirmed-before", "confirmed-ack-loss", "projection-before", "projection-ack-loss"} {
			t.Run(backend+"/"+phase, func(t *testing.T) {
				cut := &protocolCut{phase: phase}
				m := &generationModel{}
				r, s, rt, _, req := newGenerationHarnessBackend(t, backend, m, func(base generationStore) generationStore { cut.generationStore = base; return cut })
				req.Config.SharedBudget.MaxConcurrentDescendants = 1
				first, err := r.StartAgentTurn(t.Context(), req)
				if err != nil {
					t.Fatal(err)
				}
				wait, err := r.Delegate(t.Context(), first.Turn.ID, harness.DelegateRequest{MemberID: "researcher", Goal: "capacity waiting target"})
				if err != nil {
					t.Fatal(err)
				}
				cut.runID = wait.Delegation.ChildRunID
				if _, err = rt.Load(t.Context(), cut.runID); !errors.Is(err, kernel.ErrNotFound) {
					t.Fatalf("waiting dispatched: %v", err)
				}
				if _, err = s.GetInvocationByExecutionRefID(t.Context(), cut.runID); !errors.Is(err, harness.ErrNotFound) {
					t.Fatalf("waiting admitted Invocation: %v", err)
				}
				for _, source := range protocolItems(t, s, first.Turn.ID) {
					if source.Kind != harness.ItemDelegation || source.RunID != cut.runID || source.Status != harness.ItemWaiting {
						continue
					}
					var payload map[string]json.RawMessage
					if err := json.Unmarshal(source.Payload, &payload); err != nil {
						t.Fatal(err)
					}
					payload["status"] = json.RawMessage(`"cancelled"`)
					raw, err := json.Marshal(payload)
					if err != nil {
						t.Fatal(err)
					}
					forged := source
					forged.Status, forged.Seq, forged.ParentItemID, forged.Payload = harness.ItemCancelled, 0, source.ID, raw
					sum := sha256.Sum256([]byte(first.Turn.ID + "\x00" + wait.Delegation.ID + "\x00" + string(harness.ItemCancelled) + "\x00"))
					forged.ID = "hid_" + hex.EncodeToString(sum[:])[:24]
					if _, _, err = s.AppendItem(t.Context(), forged); !errors.Is(err, harness.ErrConflict) {
						t.Fatalf("public native projection minted: %v", err)
					}
				}
				calls := m.calls
				cut.armed = true
				_, firstErr := r.CancelSubtask(t.Context(), first.Turn.ID, wait.Delegation.ID, "cancel no-dispatch child")
				if phase == "none" && firstErr != nil || phase != "none" && (!errors.Is(firstErr, errCancellationPhaseCut) || !cut.hit) {
					t.Fatalf("cut not exercised: %v", firstErr)
				}
				if _, err = r.CancelSubtask(t.Context(), first.Turn.ID, wait.Delegation.ID, "resume original intent"); err != nil {
					t.Fatal(err)
				}
				if _, err = r.Cancel(t.Context(), first.Turn.ID, "stop owning Turn"); err != nil {
					t.Fatal(err)
				}
				if m.calls != calls {
					t.Fatal("waiting recovery changed physical effects")
				}
				for _, item := range protocolItems(t, s, first.Turn.ID) {
					if item.ParentItemID == harness.CancellationFenceParentItemID {
						t.Fatal("native waiting cancellation elected Host authority")
					}
				}
			})
		}
	}
}

func TestCancellationProtocolInitialRootNoDispatchAllDurableCuts(t *testing.T) {
	for _, backend := range generationBackends {
		for _, withBudget := range []bool{false, true} {
			phases := []string{"none", "creation-before", "creation-ack-loss", "atomic-before", "atomic-ack-loss"}
			if withBudget {
				phases = append(phases, "projection-before", "projection-ack-loss")
			}
			for _, phase := range phases {
				name := backend + "/plain/" + phase
				if withBudget {
					name = backend + "/budget/" + phase
				}
				t.Run(name, func(t *testing.T) {
					cut := &protocolCut{phase: phase, stopRoot: true}
					m := &generationModel{calls: 10}
					r, s, rt, native, req := newGenerationHarnessBackend(t, backend, m, func(base generationStore) generationStore { cut.generationStore = base; return cut })
					req.Config.ToolKeys, req.Config.ToolPolicies = nil, nil
					if !withBudget {
						var err error
						r, err = harness.NewRunner(harness.Dependencies{Runtime: rt, Agent: native, Store: s, Clock: generationClock{}})
						if err != nil {
							t.Fatal(err)
						}
						req.Config.SharedBudget = nil
					}
					if _, err := r.StartAgentTurn(t.Context(), req); !errors.Is(err, errCancellationPhaseCut) || !cut.startHit {
						t.Fatalf("initial admission cut: %v", err)
					}
					inv, err := s.GetInvocationByExecutionRefID(t.Context(), cut.runID)
					if err != nil {
						t.Fatal(err)
					}
					before, err := r.Load(t.Context(), inv.TurnID)
					if err != nil || before.Turn.Status != harness.TurnAccepted {
						t.Fatalf("initial Root fixture: %v", err)
					}
					cut.armed = true
					_, firstErr := r.Cancel(t.Context(), inv.TurnID, "cancel before first physical Start")
					if phase == "none" && firstErr != nil || phase != "none" && (!errors.Is(firstErr, errCancellationPhaseCut) || !cut.hit) {
						t.Fatalf("Root cut not exercised: %v", firstErr)
					}
					stopped, err := r.Cancel(t.Context(), inv.TurnID, "resume original no-dispatch intent")
					if err != nil || stopped.Turn.Status != harness.TurnCancelled {
						t.Fatalf("initial Root recovery: %+v %v", stopped.Turn, err)
					}
					if _, err = rt.Load(t.Context(), cut.runID); !errors.Is(err, kernel.ErrNotFound) {
						t.Fatalf("invented a Kernel Run: %v", err)
					}
					if _, err = r.StartAgentTurn(t.Context(), req); err != nil {
						t.Fatal(err)
					}
					if m.calls != 10 || harness.ActiveCancellationFence(protocolItems(t, s, inv.TurnID)) {
						t.Fatal("initial cancellation dispatched Model or retained fence")
					}
				})
			}
		}
	}
}

func TestCancellationProtocolPreparedHandoffNoDispatchRecoversBothControls(t *testing.T) {
	for _, backend := range generationBackends {
		for _, entry := range []string{"invocation", "subtask"} {
			t.Run(backend+"/"+entry, func(t *testing.T) {
				cut := &protocolCut{phase: "creation-ack-loss"}
				f := newProtocolFixture(t, backend, cut)
				cut.stopStart = true
				if _, err := f.r.Delegate(t.Context(), f.started.Turn.ID, harness.DelegateRequest{MemberID: "researcher", Goal: "admitted but not dispatched"}); !errors.Is(err, errCancellationPhaseCut) || !cut.startHit {
					t.Fatalf("handoff pre-dispatch cut: %v", err)
				}
				child, err := f.store.GetInvocationByExecutionRefID(t.Context(), cut.runID)
				if err != nil {
					t.Fatal(err)
				}
				started, err := f.store.GetItem(t.Context(), child.ParentItemID)
				if err != nil {
					t.Fatal(err)
				}
				var payload struct {
					DelegationID string `json:"delegationID"`
				}
				if err = json.Unmarshal(started.Payload, &payload); err != nil {
					t.Fatal(err)
				}
				operate := func() error {
					if entry == "invocation" {
						_, e := f.r.CancelInvocation(t.Context(), child.ID, "stop no-dispatch child")
						return e
					}
					_, e := f.r.CancelSubtask(t.Context(), f.started.Turn.ID, payload.DelegationID, "stop no-dispatch child")
					return e
				}
				if _, err = f.runtime.Load(t.Context(), cut.runID); !errors.Is(err, kernel.ErrNotFound) {
					t.Fatalf("pre-Create cut unexpectedly created child: %v", err)
				}
				cut.armed = true
				if err = operate(); !errors.Is(err, errCancellationPhaseCut) {
					t.Fatal(err)
				}
				if err = operate(); err != nil {
					t.Fatal(err)
				}
				if _, err = f.controller(t).Cancel(t.Context(), f.started.Turn.ID, "stop Turn"); err != nil {
					t.Fatal(err)
				}
				if harness.ActiveCancellationFence(protocolItems(t, f.store, f.started.Turn.ID)) {
					t.Fatal("prepared child intent stranded")
				}
			})
		}
	}
}

func TestCancellationProtocolFrozenStartedBeforeInvocationIsNoDispatch(t *testing.T) {
	for _, backend := range generationBackends {
		for _, entry := range []string{"subtask", "root"} {
			t.Run(backend+"/"+entry, func(t *testing.T) {
				cut := &protocolCut{phase: "creation-ack-loss"}
				f := newProtocolFixture(t, backend, cut)
				cut.stopInvocation = true
				if _, err := f.r.Delegate(t.Context(), f.started.Turn.ID, harness.DelegateRequest{MemberID: "researcher", Goal: "frozen before Invocation"}); !errors.Is(err, errCancellationPhaseCut) || !cut.invocationHit {
					t.Fatalf("pre-Invocation cut: %v", err)
				}
				var taskID string
				for _, item := range protocolItems(t, f.store, f.started.Turn.ID) {
					if item.Kind == harness.ItemDelegation && item.RunID == cut.runID {
						var p struct {
							DelegationID string `json:"delegationID"`
						}
						if err := json.Unmarshal(item.Payload, &p); err != nil {
							t.Fatal(err)
						}
						taskID = p.DelegationID
					}
				}
				if taskID == "" {
					t.Fatal("missing frozen Started source")
				}
				operate := func() error {
					if entry == "root" {
						_, e := f.controller(t).Cancel(t.Context(), f.started.Turn.ID, "stop frozen subtree")
						return e
					}
					_, e := f.r.CancelSubtask(t.Context(), f.started.Turn.ID, taskID, "stop pre-Invocation target")
					return e
				}
				if _, err := f.runtime.Load(t.Context(), cut.runID); !errors.Is(err, kernel.ErrNotFound) {
					t.Fatalf("pre-Invocation cut created native Run: %v", err)
				}
				cut.armed = true
				if err := operate(); !errors.Is(err, errCancellationPhaseCut) {
					t.Fatal(err)
				}
				if err := operate(); err != nil {
					t.Fatal(err)
				}
				if _, err := f.controller(t).Cancel(t.Context(), f.started.Turn.ID, "stop owning Turn"); err != nil {
					t.Fatal(err)
				}
				if harness.ActiveCancellationFence(protocolItems(t, f.store, f.started.Turn.ID)) {
					t.Fatal("pre-Invocation Started source stranded fence")
				}
			})
		}
	}
}

func TestCancellationProtocolWaitingToStartedNoInvocationRetainsHistory(t *testing.T) {
	for _, backend := range generationBackends {
		for _, replacement := range []bool{false, true} {
			name := backend + "/original"
			if replacement {
				name = backend + "/replacement"
			}
			t.Run(name, func(t *testing.T) {
				cut := &protocolCut{phase: "creation-ack-loss"}
				m := &generationModel{}
				r, store, rt, native, req := newGenerationHarnessBackend(t, backend, m, func(base generationStore) generationStore { cut.generationStore = base; return cut })
				req.Config.SharedBudget.MaxConcurrentDescendants = 1
				first, err := r.StartAgentTurn(t.Context(), req)
				if err != nil {
					t.Fatal(err)
				}
				request := harness.DelegateRequest{MemberID: "researcher", Goal: "waiting then admitted before Invocation"}
				wait, err := r.Delegate(t.Context(), first.Turn.ID, request)
				if err != nil {
					t.Fatal(err)
				}
				child, err := rt.Load(t.Context(), first.Subtasks[0].RunID)
				if err != nil {
					t.Fatal(err)
				}
				if ended, e := native.Resume(t.Context(), child.Run.ID, child.Run.Revision); e != nil || ended.Run.Status != kernel.RunStatusCompleted {
					t.Fatalf("release original capacity: %v", e)
				}
				cut.stopInvocation = true
				if _, err = r.Delegate(t.Context(), first.Turn.ID, request); !errors.Is(err, errCancellationPhaseCut) || !cut.invocationHit {
					t.Fatalf("Waiting -> Started cut: %v", err)
				}
				before := protocolItems(t, store, first.Turn.ID)
				if cut.runID != wait.Delegation.ChildRunID {
					t.Fatal("Waiting changed physical identity")
				}
				if !replacement {
					cut.armed = true
					if _, err = r.CancelSubtask(t.Context(), first.Turn.ID, wait.Delegation.ID, "stop pre-Invocation Started"); !errors.Is(err, errCancellationPhaseCut) {
						t.Fatal(err)
					}
					if _, err = r.CancelSubtask(t.Context(), first.Turn.ID, wait.Delegation.ID, "resume original intent"); err != nil {
						t.Fatal(err)
					}
				}
				stopped, err := r.Cancel(t.Context(), first.Turn.ID, "stop original generation")
				if err != nil {
					t.Fatal(err)
				}
				if replacement {
					root, _ := harness.TopLevelInvocation(stopped)
					if _, err = r.RetryInvocation(t.Context(), root.ID); err != nil {
						t.Fatal(err)
					}
					calls := m.calls
					if _, err = r.Cancel(t.Context(), first.Turn.ID, "old Waiting -> Started is history, not current execution"); err != nil || m.calls != calls {
						t.Fatalf("replacement history: calls=%d->%d err=%v", calls, m.calls, err)
					}
				}
				for _, original := range before {
					retained, e := store.GetItem(t.Context(), original.ID)
					if e != nil || retained.Seq != original.Seq || string(retained.Payload) != string(original.Payload) {
						t.Fatalf("rewrote admission/accounting history: %s %v", original.ID, e)
					}
				}
				if harness.ActiveCancellationFence(protocolItems(t, store, first.Turn.ID)) {
					t.Fatal("Waiting -> Started fence stranded")
				}
			})
		}
	}
}

func TestCancellationProtocolHistoricalNestedWaitingRejectsBeforeElection(t *testing.T) {
	for _, backend := range generationBackends {
		t.Run(backend, func(t *testing.T) {
			r, store, rt, _, req := newGenerationHarnessBackend(t, backend, &generationModel{})
			req.Config.SharedBudget.MaxConcurrentDescendants, req.Config.DelegationPolicy.MaxDepth = 1, 2
			first, err := r.StartAgentTurn(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			wait, err := r.DelegateByExecutionRefID(t.Context(), first.Subtasks[0].RunID, harness.DelegateRequest{MemberID: "researcher", Goal: "nested capacity wait"})
			if err != nil {
				t.Fatal(err)
			}
			stopped, err := r.Cancel(t.Context(), first.Turn.ID, "stop first generation")
			if err != nil {
				t.Fatal(err)
			}
			root, _ := harness.TopLevelInvocation(stopped)
			if _, err = r.RetryInvocation(t.Context(), root.ID); err != nil {
				t.Fatal(err)
			}
			before := protocolItems(t, store, first.Turn.ID)
			ledger, err := rt.BudgetStore().LoadBudget(t.Context(), first.Turn.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = r.CancelSubtask(t.Context(), first.Turn.ID, wait.Delegation.ID, "obsolete nested parent Run did not rotate"); !errors.Is(err, harness.ErrConflict) {
				t.Fatalf("obsolete waiting target admitted: %v", err)
			}
			after := protocolItems(t, store, first.Turn.ID)
			retained, err := rt.BudgetStore().LoadBudget(t.Context(), first.Turn.ID)
			if err != nil || len(after) != len(before) || retained.Revision != ledger.Revision || harness.ActiveCancellationFence(after) {
				t.Fatalf("historical nested control mutated successor admission/budget: %v", err)
			}
		})
	}
}

func TestCancellationProtocolLegacyIntentCannotInheritCurrentNativeCustody(t *testing.T) {
	for _, backend := range generationBackends {
		t.Run(backend, func(t *testing.T) {
			f := newProtocolFixture(t, backend, nil)
			now := generationClock{}.Now()
			raw, err := json.Marshal(map[string]string{"boundary": "cancel_scope_pending", "runID": f.root.ExecutionRefID})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err = f.store.AppendItem(t.Context(), harness.Item{ID: "legacy-original-cancel", TurnID: f.started.Turn.ID, RunID: f.root.ExecutionRefID, Kind: harness.ItemDiagnostic, Status: harness.ItemStarted, ParentItemID: harness.CancellationFenceParentItemID, Payload: raw, CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			before, err := f.runtime.Load(t.Context(), f.root.ExecutionRefID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.r.Cancel(t.Context(), f.started.Turn.ID, "do not re-sign historical custody"); !errors.Is(err, harness.ErrCancellationOutcomeUnknown) {
				t.Fatal(err)
			}
			after, err := f.runtime.Load(t.Context(), f.root.ExecutionRefID)
			if err != nil || after.Run.Revision != before.Run.Revision || !harness.ActiveCancellationFence(protocolItems(t, f.store, f.started.Turn.ID)) {
				t.Fatalf("legacy intent upgraded or mutated Kernel: %v", err)
			}
		})
	}
}
