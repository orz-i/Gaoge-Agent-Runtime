package harnesspostgres_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	nativesqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

var errRemotePhaseCut = errors.New("interrupted original operation or product projection")
var errProtocolUnknown = errors.New("original protocol operation outcome unknown")
var protocolKey = []byte("original-test-protocol-key-32-bytes")

type remoteGenerationPolicy struct{}

func (remoteGenerationPolicy) PrepareDelegation(_ context.Context, _ tools.ExecutionRequest, q harness.DelegateRequest) (harness.DelegateRequest, error) {
	if q.MemberID != "researcher" {
		return q, harness.ErrInvalidRequest
	}
	q.MemberRevision, q.Remote = "v3", true
	q.Agent = agent.StartRequest{}
	return q, nil
}

type nativeRemoteState struct {
	Owner    string `json:"owner"`
	Task     string `json:"task"`
	CancelID string `json:"cancelID"`
	Returned bool   `json:"returned"`
	Receipt  string `json:"receipt"`
	Proof    string `json:"proof"`
}

// The fixture models a protocol's native durable admission and original receipt,
// not a Host cancellation callback. Real A2A/ACP wire behavior is tested in their
// own modules and continuation-e2e; this matrix injects actual Store boundaries.
type protocolRemote struct {
	runtime          *kernel.Runtime
	request          agent.StartRequest
	owner            string
	known, foreign   atomic.Bool
	calls            atomic.Int64
	sends            atomic.Int64
	entered, release chan struct{}
}

func (p *protocolRemote) RemoteRuntime() *kernel.Runtime { return p.runtime }
func (p *protocolRemote) MatchesRemoteDelegation(d handoff.Delegation) bool {
	return handoff.RemoteGoalOnly(d) && d.Remote && d.MemberID == "researcher" && d.MemberRevision == "v3" && d.ChildRunID != ""
}
func (p *protocolRemote) decode(s kernel.Snapshot) (nativeRemoteState, error) {
	var state nativeRemoteState
	if json.Unmarshal(s.State, &state) != nil || state.Owner != p.owner || state.Task != s.Run.ID || s.Run.Kind != handoff.RemoteAgentRunKind {
		return state, handoff.ErrChildRunUnverified
	}
	proof := state.Proof
	state.Proof = ""
	if !handoff.VerifyRemoteProof(protocolKey, "test.native.remote", s, state, proof) ||
		s.Run.Status != kernel.RunStatusRunning && (!state.Returned || state.Receipt != state.CancelID || state.CancelID == "") {
		return state, handoff.ErrChildRunUnverified
	}
	state.Proof = proof
	return state, nil
}
func (p *protocolRemote) ObservesFrozenRemoteShadow(rt *kernel.Runtime, d handoff.Delegation, s kernel.Snapshot) bool {
	_, err := p.decode(s)
	return rt == p.runtime && p.MatchesRemoteDelegation(d) && err == nil && s.Run.ID == p.request.ID &&
		s.Run.Actor == p.request.Actor && s.Run.Thread == p.request.Thread && s.Run.RequestID == p.request.RequestID && s.Run.Goal == p.request.Goal
}
func (p *protocolRemote) encode(s kernel.Snapshot, state nativeRemoteState, revision uint64, status kernel.RunStatus) json.RawMessage {
	state.Proof = ""
	mac, err := handoff.RemoteProofMAC(protocolKey, "test.native.remote", s, state, revision, status, nil, nil, "", "")
	if err != nil {
		panic(err)
	}
	state.Proof = hex.EncodeToString(mac)
	raw, err := json.Marshal(state)
	if err != nil {
		panic(err)
	}
	return raw
}
func (p *protocolRemote) apply(ctx context.Context, s kernel.Snapshot, state nativeRemoteState, status kernel.RunStatus, event string) (kernel.Snapshot, error) {
	return handoff.CommitRemoteEffect(ctx, p.runtime, s, kernel.Mutation{Status: status,
		State: p.encode(s, state, s.Run.Revision+1, status), Events: []kernel.EventDraft{{Type: event}}}, protocolKey, "test.native.remote", nil)
}
func (p *protocolRemote) StartRun(ctx context.Context, q agent.StartRequest) (kernel.Snapshot, error) {
	if !agent.SupportsRemoteGoalOnly(q) {
		return kernel.Snapshot{}, handoff.ErrChildRunUnverified
	}
	p.request = q
	s := kernel.Snapshot{Run: kernel.Run{ID: q.ID, Kind: handoff.RemoteAgentRunKind, Actor: q.Actor, Thread: q.Thread, RequestID: q.RequestID, Goal: q.Goal, LogicalParentRunID: q.LogicalParentRunID, Status: kernel.RunStatusRunning, Revision: 1}}
	state := nativeRemoteState{Owner: p.owner, Task: q.ID}
	s, err := p.runtime.Create(ctx, kernel.CreateRequest{ID: q.ID, Kind: s.Run.Kind, Actor: q.Actor, Thread: q.Thread, RequestID: q.RequestID,
		Goal: q.Goal, LogicalParentRunID: q.LogicalParentRunID, State: p.encode(s, state, 1, kernel.RunStatusRunning)})
	if err != nil {
		return s, err
	}
	input, err := json.Marshal(q)
	if err != nil {
		return s, err
	}
	mutation := kernel.Mutation{Status: kernel.RunStatusRunning, State: p.encode(s, state, 2, kernel.RunStatusRunning)}
	s, err = handoff.CommitRemoteEffect(ctx, p.runtime, s, mutation, protocolKey, "test.native.remote", input)
	if err == nil {
		p.sends.Add(1)
	}
	return s, err
}
func (p *protocolRemote) LoadRun(ctx context.Context, id string) (kernel.Snapshot, error) {
	s, err := p.runtime.Load(ctx, id)
	if err != nil {
		return s, err
	}
	state, err := p.decode(s)
	if err != nil {
		return s, err
	}
	if p.foreign.Load() {
		s.Run.Goal = "foreign task"
		return s, nil
	}
	if s.Run.Status != kernel.RunStatusRunning {
		return s, nil
	}
	if state.CancelID == "" {
		return s, nil
	}
	if !state.Returned || !p.known.Load() {
		return s, errProtocolUnknown
	}
	state.Receipt = state.CancelID
	return p.apply(ctx, s, state, kernel.RunStatusCancelled, "test.remote.receipt")
}
func (p *protocolRemote) CancelRemote(ctx context.Context, id string, revision uint64) (kernel.Snapshot, error) {
	s, err := p.runtime.Load(ctx, id)
	if err != nil {
		return s, err
	}
	if s.Run.Revision != revision {
		return s, kernel.ErrConflict
	}
	state, err := p.decode(s)
	if err != nil {
		return s, err
	}
	if s.Run.Status != kernel.RunStatusRunning {
		return s, nil
	}
	if state.CancelID != "" {
		return p.LoadRun(ctx, id)
	}
	state.CancelID = id + ":cancel:1"
	s, err = p.apply(ctx, s, state, kernel.RunStatusRunning, "test.remote.cancel_admitted")
	if err != nil {
		return s, err
	}
	p.calls.Add(1)
	if p.entered != nil {
		close(p.entered)
		<-p.release
	}
	state.Returned = true
	s, err = p.apply(context.WithoutCancel(ctx), s, state, kernel.RunStatusRunning, "test.remote.returned")
	if err != nil {
		return s, err
	}
	return p.LoadRun(ctx, id)
}

type remoteProtocolStore struct {
	generationStore
	remote                   *protocolRemote
	kernel                   generationKernelPorts
	phase                    string
	hit                      bool
	claimReady, claimProceed chan struct{}
	claimOnce                sync.Once
	reopen                   func() kernel.Store
	relations                *runrelation.Registry
	beforeRemoteCreate       func(context.Context, kernel.Record) error
}

func (s *remoteProtocolStore) setGenerationReopen(reopen func() kernel.Store) { s.reopen = reopen }

func (s *remoteProtocolStore) setGenerationRelations(r *runrelation.Registry) { s.relations = r }

func (*remoteProtocolStore) hostProtocolFixture() bool { return true }
func (s *remoteProtocolStore) generationRemote(rt *kernel.Runtime) handoff.ChildRunnerResolver {
	s.remote.runtime = rt
	return handoff.ChildRunnerResolverFunc(func(context.Context, handoff.Delegation) (handoff.ChildRunner, error) { return s.remote, nil })
}
func (s *remoteProtocolStore) wrapGenerationKernel(k kernel.Store) kernel.Store {
	s.kernel = k.(generationKernelPorts)
	return &remoteProtocolKernel{generationKernelPorts: s.kernel, cut: s}
}

type remoteProtocolKernel struct {
	generationKernelPorts
	cut *remoteProtocolStore
}

func (s *remoteProtocolKernel) Create(ctx context.Context, record kernel.Record, events []kernel.EventDraft) (kernel.Snapshot, error) {
	if record.Run.Kind == handoff.RemoteAgentRunKind && s.cut.beforeRemoteCreate != nil {
		if err := s.cut.beforeRemoteCreate(ctx, record); err != nil {
			return kernel.Snapshot{}, err
		}
	}
	return s.generationKernelPorts.Create(ctx, record, events)
}

func (s *remoteProtocolKernel) Commit(ctx context.Context, id string, revision uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	p := s.cut
	stage := ""
	for _, event := range m.Events {
		switch event.Type {
		case "test.remote.cancel_admitted":
			stage = "admission"
		case "test.remote.returned":
			stage = "return"
		case "test.remote.receipt":
			stage = "receipt"
		case "tool.receipt_recovered":
			stage = "tool-return"
		}
	}
	if stage == "admission" && p.claimReady != nil {
		p.claimOnce.Do(func() { close(p.claimReady); <-p.claimProceed })
	}
	cut := stage != "" && !p.hit && strings.HasPrefix(p.phase, stage+"-")
	if cut {
		p.hit = true
		if strings.HasSuffix(p.phase, "before") {
			return kernel.Snapshot{}, false, errRemotePhaseCut
		}
	}
	out, changed, err := s.generationKernelPorts.Commit(ctx, id, revision, m, a)
	if cut && err == nil {
		return kernel.Snapshot{}, changed, errRemotePhaseCut
	}
	return out, changed, err
}

type remoteFixture struct {
	r       *harness.Runner
	store   generationStore
	runtime *kernel.Runtime
	agent   *agent.Runner
	started harness.Snapshot
	child   harness.Invocation
	remote  *protocolRemote
	cut     *remoteProtocolStore
}

func newRemoteFixture(t *testing.T, backend string) remoteFixture {
	t.Helper()
	p := &protocolRemote{owner: "original-protocol"}
	cut := &remoteProtocolStore{remote: p}
	r, s, rt, a, req := newGenerationHarnessBackend(t, backend, &generationModel{}, func(base generationStore) generationStore { cut.generationStore = base; return cut })
	started, err := r.StartAgentTurn(t.Context(), req)
	if err != nil || len(started.Subtasks) != 1 {
		t.Fatalf("remote fixture: %+v %v", started.Turn, err)
	}
	child, err := s.GetInvocationByExecutionRefID(t.Context(), started.Subtasks[0].RunID)
	if err != nil {
		t.Fatal(err)
	}
	return remoteFixture{r: r, store: s, runtime: rt, agent: a, started: started, child: child, remote: p, cut: cut}
}
func (f remoteFixture) controller(t *testing.T) *harness.Runner {
	t.Helper()
	c, err := handoff.New(handoff.Config{Local: f.agent, PrepareLocal: true, Remote: f.cut.generationRemote(f.runtime)})
	if err != nil {
		t.Fatal(err)
	}
	r, err := harness.NewRunner(harness.Dependencies{Runtime: f.runtime, Agent: f.agent, Store: f.store, Handoffs: c, Relations: f.cut.relations})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func (f remoteFixture) cancel(t *testing.T, r *harness.Runner, entry string) error {
	t.Helper()
	switch entry {
	case "invocation":
		_, err := r.CancelInvocation(t.Context(), f.child.ID, "original native operation")
		return err
	case "subtask":
		_, err := r.CancelSubtask(t.Context(), f.started.Turn.ID, f.started.Subtasks[0].ID, "original native operation")
		return err
	default:
		_, err := r.Cancel(t.Context(), f.started.Turn.ID, "original native operation")
		return err
	}
}
func (f remoteFixture) assertNoHostAuthority(t *testing.T) {
	t.Helper()
	items, err := f.store.ListItems(t.Context(), f.started.Turn.ID, 0, 500)
	if err != nil || hasLegacyCancellationItem(items) {
		t.Fatalf("remote operation elected Host authority: %v", err)
	}
}

func TestCancellationProtocolBeforeShadowCreateReturnsExactParentToolReceipt(t *testing.T) {
	for _, backend := range generationBackends {
		for _, phase := range []string{"initial-return", "tool-return-before"} {
			t.Run(backend+"/"+phase, func(t *testing.T) {
				ctx := t.Context()
				peer := &protocolRemote{owner: "original-protocol"}
				cut := &remoteProtocolStore{phase: phase, remote: peer}
				m := &generationModel{}
				runner, store, rt, native, req := newGenerationHarnessBackend(t, backend, m, func(base generationStore) generationStore {
					cut.generationStore = base
					return cut
				})
				const reason = "cancel before the protocol sends"
				var childID string
				cut.beforeRemoteCreate = func(ctx context.Context, record kernel.Record) error {
					if childID != "" {
						t.Fatal("parent recovery retried remote Create")
					}
					childID = record.Run.ID
					owner, err := store.GetInvocationByExecutionRefID(ctx, childID)
					if err != nil {
						t.Fatal(err)
					}
					_, err = runner.CancelInvocation(ctx, owner.ID, reason)
					if err != nil {
						t.Fatalf("cancellation failed before remote Create: %v", err)
					}
					return nil
				}
				started, startErr := runner.StartAgentTurn(ctx, req)
				root, ok := harness.TopLevelInvocation(started)
				if !ok || childID == "" || len(started.Subtasks) != 1 || started.Subtasks[0].RunID != childID || started.Subtasks[0].Status != "cancelled" {
					t.Fatalf("missing original cancellation projection: %+v (%v)", started.Subtasks, startErr)
				}
				decision, err := rt.LoadCreationDecision(ctx, childID)
				if err != nil || decision.Status != kernel.RunStatusCancelled || decision.Reason != reason || decision.LogicalParentRunID != root.ExecutionRefID {
					t.Fatalf("missing original native cancellation: %+v (%v)", decision, err)
				}
				toolID := budget.ToolReservationID(root.ExecutionRefID, "delegate")
				if phase == "tool-return-before" {
					pending, err := rt.LoadEffect(ctx, toolID)
					if !errors.Is(startErr, errRemotePhaseCut) || !cut.hit || err != nil || pending.Phase != kernel.EffectPending || len(pending.Outcome) != 0 {
						t.Fatalf("original parent return was not interrupted: %+v (%v, %v)", pending, startErr, err)
					}
					parent, err := rt.Load(ctx, root.ExecutionRefID)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = native.Resume(ctx, parent.Run.ID, parent.Run.Revision); err != nil {
						t.Fatalf("resuming exact parent Tool receipt: %v", err)
					}
				} else if startErr != nil {
					t.Fatalf("parent Tool did not return the native cancellation: %v", startErr)
				}
				received, err := rt.LoadEffect(ctx, toolID)
				var outcome struct {
					Result tools.ExecutionResult `json:"result"`
				}
				var content struct {
					ChildRunID string         `json:"childRunID"`
					Status     handoff.Status `json:"status"`
				}
				if err != nil || (received.Phase != kernel.EffectRecorded && received.Phase != kernel.EffectConsumed) ||
					json.Unmarshal(received.Outcome, &outcome) != nil || outcome.Result.Receipt.ExecutionID != "delegate" ||
					outcome.Result.Receipt.OwnerReceiptDigest != kernel.Digest(decision) || json.Unmarshal(outcome.Result.Content, &content) != nil ||
					content.ChildRunID != childID || content.Status != handoff.StatusCancelled {
					t.Fatalf("parent receipt did not bind the exact native cancellation: %+v (%v)", received, err)
				}
				if _, err = rt.Load(ctx, childID); !errors.Is(err, kernel.ErrNotFound) || peer.sends.Load() != 0 || peer.calls.Load() != 0 {
					t.Fatalf("uncreated child issued a remote effect: shadow=%v sends=%d cancels=%d", err, peer.sends.Load(), peer.calls.Load())
				}
			})
		}
	}
}

func TestCancellationProtocolUnknownEffectsNeverReenterOrBorrowNativeProof(t *testing.T) {
	for _, backend := range generationBackends {
		for _, entry := range []string{"root", "invocation", "subtask"} {
			for _, inside := range []bool{false, true} {
				name := backend + "/" + entry + "/returned"
				if inside {
					name = backend + "/" + entry + "/inside"
				}
				t.Run(name, func(t *testing.T) {
					f := newRemoteFixture(t, backend)
					if inside {
						f.remote.entered, f.remote.release = make(chan struct{}), make(chan struct{})
					}
					done := make(chan error, 1)
					go func() { done <- f.cancel(t, f.r, entry) }()
					if inside {
						defer func() { close(f.remote.release); <-done }()
						select {
						case <-f.remote.entered:
						case <-time.After(10 * time.Second):
							t.Fatal("protocol callback not entered")
						}
					} else if err := <-done; !errors.Is(err, errProtocolUnknown) {
						t.Fatal(err)
					}
					for range 2 {
						if err := f.cancel(t, f.controller(t), entry); !errors.Is(err, harness.ErrCancellationOutcomeUnknown) {
							t.Fatal(err)
						}
					}
					if f.remote.calls.Load() != 1 {
						t.Fatal("unknown protocol operation redispatched")
					}
					s, err := f.runtime.Load(t.Context(), f.child.ExecutionRefID)
					if err != nil || s.Run.Status != kernel.RunStatusRunning {
						t.Fatalf("unknown remote operation retired: %s %v", s.Run.Status, err)
					}
					f.assertNoHostAuthority(t)
				})
			}
		}
	}
}

func TestCancellationProtocolKernelTerminalDoesNotSignRemoteReceipt(t *testing.T) {
	for _, backend := range generationBackends {
		t.Run(backend, func(t *testing.T) {
			f := newRemoteFixture(t, backend)
			if err := f.cancel(t, f.r, "invocation"); !errors.Is(err, errProtocolUnknown) {
				t.Fatal(err)
			}
			s, err := f.runtime.Load(t.Context(), f.child.ExecutionRefID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.runtime.Cancel(t.Context(), s.Run.ID, s.Run.Revision, "bare local terminal"); !errors.Is(err, kernel.ErrEffectPending) {
				t.Fatal(err)
			}
			if err = f.cancel(t, f.controller(t), "invocation"); !errors.Is(err, harness.ErrCancellationOutcomeUnknown) {
				t.Fatal("bare Kernel terminal forged a protocol receipt")
			}
			if f.remote.calls.Load() != 1 {
				t.Fatal("forged local terminal replayed remote operation")
			}
		})
	}
}

func TestCancellationProtocolRootCannotRedispatchUnknownDescendant(t *testing.T) {
	for _, backend := range generationBackends {
		t.Run(backend, func(t *testing.T) {
			f := newRemoteFixture(t, backend)
			for range 2 {
				if err := f.cancel(t, f.controller(t), "root"); !errors.Is(err, harness.ErrCancellationOutcomeUnknown) {
					t.Fatal(err)
				}
			}
			if f.remote.calls.Load() != 1 {
				t.Fatal("root replayed unknown descendant")
			}
			f.assertNoHostAuthority(t)
		})
	}
}

func TestCancellationProtocolOriginalOwnerReconcilesWithoutRedispatch(t *testing.T) {
	for _, backend := range generationBackends {
		t.Run(backend, func(t *testing.T) {
			f := newRemoteFixture(t, backend)
			if err := f.cancel(t, f.r, "invocation"); !errors.Is(err, errProtocolUnknown) {
				t.Fatal(err)
			}
			f.remote.known.Store(true)
			foreign := &protocolRemote{runtime: f.runtime, request: f.remote.request, owner: "foreign-protocol"}
			route, err := handoff.New(handoff.Config{Local: f.agent, PrepareLocal: true, Remote: handoff.ChildRunnerResolverFunc(func(context.Context, handoff.Delegation) (handoff.ChildRunner, error) { return foreign, nil })})
			if err != nil {
				t.Fatal(err)
			}
			foreignHost, err := harness.NewRunner(harness.Dependencies{Runtime: f.runtime, Agent: f.agent, Store: f.store, Handoffs: route, Relations: f.cut.relations})
			if err != nil {
				t.Fatal(err)
			}
			if err = f.cancel(t, foreignHost, "invocation"); err == nil || foreign.calls.Load() != 0 {
				t.Fatal("foreign protocol inherited original admission")
			}
			f.remote.foreign.Store(true)
			if err := f.cancel(t, f.controller(t), "invocation"); err == nil {
				t.Fatal("foreign same-ID original receipt accepted")
			}
			f.remote.foreign.Store(false)
			if err := f.cancel(t, f.controller(t), "invocation"); err != nil {
				t.Fatal(err)
			}
			s, err := f.runtime.Load(t.Context(), f.child.ExecutionRefID)
			if err != nil {
				t.Fatal(err)
			}
			state, err := f.remote.decode(s)
			if err != nil || s.Run.Status != kernel.RunStatusCancelled || state.Receipt != s.Run.ID+":cancel:1" || f.remote.calls.Load() != 1 {
				t.Fatalf("original receipt lost or replayed: %+v %v", state, err)
			}
			effect, err := f.runtime.LoadEffect(t.Context(), "remote:"+s.Run.ID)
			if err != nil || effect.Kind != "remote" || effect.Phase != kernel.EffectConsumed || !json.Valid(effect.Outcome) {
				t.Fatalf("signed receipt did not close the original operation: %+v %v", effect, err)
			}
			f.assertNoHostAuthority(t)
		})
	}
}

func TestCancellationProtocolNativeDurableCutRecovery(t *testing.T) {
	for _, backend := range generationBackends {
		for _, entry := range []string{"invocation", "subtask"} {
			for _, phase := range []string{"admission-before", "admission-ack-loss", "return-before", "return-ack-loss", "receipt-before", "receipt-ack-loss"} {
				t.Run(backend+"/"+entry+"/"+phase, func(t *testing.T) {
					f := newRemoteFixture(t, backend)
					f.cut.phase = phase
					f.remote.known.Store(true)
					if err := f.cancel(t, f.r, entry); (phase != "receipt-ack-loss" && !errors.Is(err, errRemotePhaseCut) || phase == "receipt-ack-loss" && err != nil) || !f.cut.hit {
						t.Fatalf("native cut not reached: hit=%t %v", f.cut.hit, err)
					}
					unknown := phase == "admission-ack-loss" || phase == "return-before"
					for range 2 {
						err := f.cancel(t, f.controller(t), entry)
						if unknown && !errors.Is(err, harness.ErrCancellationOutcomeUnknown) || !unknown && err != nil {
							t.Fatalf("original recovery: %v", err)
						}
					}
					calls := int64(1)
					if phase == "admission-ack-loss" {
						calls = 0
					}
					if f.remote.calls.Load() != calls {
						t.Fatalf("native operation replayed: got=%d want=%d", f.remote.calls.Load(), calls)
					}
					s, err := f.runtime.Load(t.Context(), f.child.ExecutionRefID)
					if err != nil {
						t.Fatal(err)
					}
					want := kernel.RunStatusCancelled
					if unknown {
						want = kernel.RunStatusRunning
					}
					if s.Run.Status != want {
						t.Fatalf("native obligation lost: got=%s want=%s", s.Run.Status, want)
					}
					f.assertNoHostAuthority(t)
				})
			}
		}
	}
}

func TestCancellationProtocolPublicAppendCannotMintClaimsOrReceipts(t *testing.T) {
	for _, backend := range generationBackends {
		t.Run(backend, func(t *testing.T) {
			f := newRemoteFixture(t, backend)
			now := generationClock{}.Now()
			for _, item := range []harness.Item{
				{ID: "hcanceleffect_forged", ParentItemID: "harness.cancel.effect"},
				{ID: "hcanceleffectdone_forged", ParentItemID: "hcanceleffect_forged"},
				{ID: "ordinary-attachment", ParentItemID: "hcanceleffect_forged"},
			} {
				item.TurnID, item.RunID, item.Kind, item.Status, item.Payload, item.CreatedAt, item.UpdatedAt = f.started.Turn.ID, f.child.ExecutionRefID, harness.ItemDiagnostic, harness.ItemStarted, json.RawMessage(`{}`), now, now
				if _, _, err := f.store.AppendItem(t.Context(), item); !errors.Is(err, harness.ErrConflict) {
					t.Fatalf("retired authority append accepted: %s %v", item.ID, err)
				}
			}
			if f.remote.calls.Load() != 0 {
				t.Fatal("product append dispatched protocol")
			}
		})
	}
}

func TestCancellationProtocolTerminalCompetesWithNativeAdmission(t *testing.T) {
	for _, backend := range generationBackends {
		t.Run(backend, func(t *testing.T) {
			f := newRemoteFixture(t, backend)
			f.cut.claimReady, f.cut.claimProceed = make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			go func() { done <- f.cancel(t, f.r, "invocation") }()
			select {
			case <-f.cut.claimReady:
			case <-time.After(10 * time.Second):
				t.Fatal("native admission not reached")
			}
			// The actual protocol owner records its original terminal receipt before
			// the delayed cancellation CAS; a product projection cannot elect it.
			s, err := f.runtime.Load(t.Context(), f.child.ExecutionRefID)
			if err != nil {
				t.Fatal(err)
			}
			state, err := f.remote.decode(s)
			if err != nil {
				t.Fatal(err)
			}
			state.CancelID, state.Returned, state.Receipt = s.Run.ID+":original", true, s.Run.ID+":original"
			if _, err = f.remote.apply(t.Context(), s, state, kernel.RunStatusCancelled, "test.remote.receipt"); err != nil {
				t.Fatal(err)
			}
			close(f.cut.claimProceed)
			if err = <-done; err != nil {
				t.Fatalf("delayed cancel did not observe original signed terminal receipt: %v", err)
			}
			if f.remote.calls.Load() != 0 {
				t.Fatal("delayed native admission entered after original terminal receipt")
			}
			if err = f.cancel(t, f.controller(t), "invocation"); err != nil {
				t.Fatal(err)
			}
			f.assertNoHostAuthority(t)
		})
	}
}

func TestCancellationProtocolAdmittedCallbackBlocksTerminalUntilOriginalReturn(t *testing.T) {
	for _, backend := range generationBackends {
		t.Run(backend, func(t *testing.T) {
			f := newRemoteFixture(t, backend)
			f.remote.entered, f.remote.release = make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			finished := make(chan struct{})
			var release sync.Once
			go func() { defer close(finished); done <- f.cancel(t, f.r, "invocation") }()
			defer func() { release.Do(func() { close(f.remote.release) }); <-finished }()
			select {
			case <-f.remote.entered:
			case <-time.After(10 * time.Second):
				t.Fatal("admitted callback did not enter")
			}
			f.remote.known.Store(true)
			if err := f.cancel(t, f.controller(t), "invocation"); !errors.Is(err, harness.ErrCancellationOutcomeUnknown) {
				t.Fatalf("in-flight original callback acknowledged prematurely: %v", err)
			}
			child, err := f.store.GetInvocation(t.Context(), f.child.ID)
			if err != nil || child.Status != f.child.Status || child.Revision != f.child.Revision || f.remote.calls.Load() != 1 {
				t.Fatalf("terminal product projection bypassed native admission: %+v %v", child, err)
			}
			release.Do(func() { close(f.remote.release) })
			if err = <-done; err != nil {
				t.Fatal(err)
			}
			if err = f.cancel(t, f.controller(t), "invocation"); err != nil || f.remote.calls.Load() != 1 {
				t.Fatalf("original return replayed protocol: %v", err)
			}
			f.assertNoHostAuthority(t)
		})
	}
}

func TestCancellationProtocolSQLiteReopenKeepsOriginalOperation(t *testing.T) {
	for _, phase := range []string{"admission-before", "admission-ack-loss", "return-before", "return-ack-loss", "receipt-before", "receipt-ack-loss"} {
		t.Run(phase, func(t *testing.T) {
			f := newRemoteFixture(t, "native-sqlite")
			f.cut.phase = phase
			f.remote.known.Store(true)
			if err := f.cancel(t, f.r, "invocation"); (phase != "receipt-ack-loss" && !errors.Is(err, errRemotePhaseCut) || phase == "receipt-ack-loss" && err != nil) || !f.cut.hit {
				t.Fatalf("native cut not reached: %v", err)
			}
			if f.cut.reopen == nil {
				t.Fatal("missing real SQLite reopen")
			}
			fresh := f.cut.reopen().(*nativesqlite.Store)
			rt, err := kernel.New(kernel.Dependencies{Store: fresh})
			if err != nil {
				t.Fatal(err)
			}
			f.cut.relations, err = runrelation.New(nativesqlite.NewRunRelationStore(fresh), nil)
			if err != nil {
				t.Fatal(err)
			}
			f.runtime, f.remote.runtime = rt, rt
			f.agent, err = agent.NewRunner(agent.Dependencies{Runtime: rt, Model: &generationModel{calls: 10}})
			if err != nil {
				t.Fatal(err)
			}
			unknown := phase == "admission-ack-loss" || phase == "return-before"
			err = f.cancel(t, f.controller(t), "invocation")
			if unknown && !errors.Is(err, harness.ErrCancellationOutcomeUnknown) || !unknown && err != nil {
				t.Fatalf("reopened operation lost original disposition: %v", err)
			}
			calls := int64(1)
			if phase == "admission-ack-loss" {
				calls = 0
			}
			if f.remote.calls.Load() != calls {
				t.Fatalf("SQLite reopen replayed operation: got=%d want=%d", f.remote.calls.Load(), calls)
			}
			f.assertNoHostAuthority(t)
		})
	}
}
