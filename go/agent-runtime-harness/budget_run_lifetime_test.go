package harness

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

func TestRunBudgetLifetimeEndsOnlyOnCommittedTerminalSnapshot(t *testing.T) {
	_, fixtureAuthority, request := hostedBudgetFixture(t, budget.Limits{MaxConcurrentDescendants: 3})
	rt, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	shared := bindHostedBudgetAuthority(t, rt, fixtureAuthority)
	r, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: budgetFixtureModelFunc(func(context.Context, model.Request) (model.Response, error) {
		return model.Response{Content: "done"}, nil
	}), BoundedBudget: mustBudgetAdapter(t, shared)})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := r.PrepareRun(t.Context(), agent.StartRequest{ID: request.RunID, Actor: kernel.ActorRef{TenantID: "audit", ActorID: "actor"}, Thread: kernel.ThreadRef{Kind: "test", ID: "thread"}, Goal: "finish"})
	if err != nil || prepared.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("prepare=%+v %v", prepared.Run, err)
	}
	ledger, err := rt.BudgetStore().LoadBudget(t.Context(), "hosted-budget-turn")
	if err != nil || ledger.FinishedRuns[request.RunID] {
		t.Fatalf("nonterminal budget ended: %v", err)
	}
	result, err := r.Resume(t.Context(), prepared.Run.ID, prepared.Run.Revision)
	if err != nil || result.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("complete=%+v %v", result.Run, err)
	}
	ledger, err = rt.BudgetStore().LoadBudget(t.Context(), "hosted-budget-turn")
	if err != nil || !ledger.FinishedRuns[request.RunID] {
		t.Fatalf("terminal budget not ended: %v", err)
	}
}

func TestDescendantAdmissionReconcilesCommittedFailureAndFreezesCapacityWait(t *testing.T) {
	store, shared, request := hostedBudgetFixture(t, budget.Limits{MaxConcurrentDescendants: 1})
	runtime := shared.dependencies.Runtime
	if err := admitBudgetFixtureRun(t.Context(), shared, request.RunID); err != nil {
		t.Fatal(err)
	}
	runner := &Runner{store: store, runtime: runtime, budgets: shared, clock: hostedBudgetClock{}}
	turn, err := store.GetTurn(t.Context(), "hosted-budget-turn")
	if err != nil {
		t.Fatal(err)
	}
	parent := Invocation{ExecutionRefID: request.RunID}
	a := handoff.Delegation{ID: "delegation-a", ChildRunID: "child-a", NativeLocal: true, Status: handoff.StatusQueued}
	if err = runner.admitDelegationChild(t.Context(), turn, parent, a); err != nil {
		t.Fatal(err)
	}
	child, err := createBudgetChildFixture(t.Context(), shared, a.ChildRunID, request.RunID, budget.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	b := handoff.Delegation{ID: "delegation-b", ChildRunID: "child-b", NativeLocal: true, Status: handoff.StatusQueued, Instructions: "frozen input"}
	if err = runner.admitDelegationChild(t.Context(), turn, parent, b); !errors.Is(err, budget.ErrWaiting) {
		t.Fatal(err)
	}
	b.MemberRevision = "frozen-revision"
	if _, err = runner.recordDelegationItem(t.Context(), turn, parent, b, ItemWaiting, ""); err != nil {
		t.Fatal(err)
	}
	frozen, found, err := runner.frozenDelegation(t.Context(), turn.ID, b.ID)
	if err != nil || !found || frozen.Instructions != b.Instructions {
		t.Fatalf("frozen=%+v %v", frozen, err)
	}
	b.MemberRevision = ""
	ledger, err := store.LoadBudget(t.Context(), turn.ID)
	if err != nil || ledger.View("").Usage.ChildRuns != 1 || len(ledger.Runs) != 2 {
		t.Fatalf("queued charged a child: %+v %v", ledger, err)
	}
	_, err = runtime.Apply(t.Context(), child.Run.ID, child.Run.Revision, kernel.Mutation{Status: kernel.RunStatusFailed, State: child.State, ErrorCode: "test.failure", ErrorDetail: "committed failure"})
	if err != nil {
		t.Fatal(err)
	}
	// Terminal commit itself released capacity, even if Host projection was lost.
	restarted := &Runner{store: store, runtime: runtime, budgets: shared, clock: hostedBudgetClock{}}
	if err = restarted.admitDelegationChild(t.Context(), turn, parent, b); err != nil {
		t.Fatal(err)
	}
	if _, err = createBudgetChildFixture(t.Context(), shared, b.ChildRunID, request.RunID, budget.Limits{}); err != nil {
		t.Fatal(err)
	}
	ledger, err = store.LoadBudget(t.Context(), turn.ID)
	if err != nil || !ledger.FinishedRuns[a.ChildRunID] || ledger.View("").Usage.ChildRuns != 2 || ledger.View("").UnfinishedDescendants != 1 {
		t.Fatalf("recovered=%+v %v", ledger, err)
	}
}

// Projection can fail only after real Kernel admission. Host retries cannot
// fabricate an enrollment or charge the same original child twice.
type budgetProjectionCrashStore struct{ *MemoryStore }

func (store budgetProjectionCrashStore) AppendItem(ctx context.Context, item Item) (Item, bool, error) {
	if item.Kind == ItemBudget {
		return Item{}, false, errors.New("injected budget projection crash")
	}
	return store.MemoryStore.AppendItem(ctx, item)
}

func TestChildRegistrationProjectionCrashCanReplayOriginalRunID(t *testing.T) {
	store, shared, request := hostedBudgetFixture(t, budget.Limits{MaxChildRuns: 1, MaxConcurrentDescendants: 1})
	runtime := shared.dependencies.Runtime
	if err := admitBudgetFixtureRun(t.Context(), shared, request.RunID); err != nil {
		t.Fatal(err)
	}
	turn, err := store.GetTurn(t.Context(), "hosted-budget-turn")
	if err != nil {
		t.Fatal(err)
	}
	parent := Invocation{ExecutionRefID: request.RunID}
	delegation := handoff.Delegation{ID: "crashed", ChildRunID: "child-crashed", NativeLocal: true, Status: handoff.StatusQueued}
	failed := &Runner{store: budgetProjectionCrashStore{store.MemoryStore}, runtime: runtime, budgets: shared, clock: hostedBudgetClock{}}
	if err = failed.admitDelegationChild(t.Context(), turn, parent, delegation); err != nil {
		t.Fatalf("read-only preview projected a budget: %v", err)
	}
	if _, e := runtime.Load(t.Context(), delegation.ChildRunID); !errors.Is(e, kernel.ErrNotFound) {
		t.Fatalf("child unexpectedly exists: %v", e)
	}
	if _, err = createBudgetChildFixture(t.Context(), shared, delegation.ChildRunID, request.RunID, budget.Limits{}); err != nil {
		t.Fatal(err)
	}
	admitted, err := runtime.BudgetStore().LoadBudget(t.Context(), turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = projectBudgetItem(t.Context(), failed.store, nil, failed.clock, admitted); err == nil {
		t.Fatal("fault not injected after native budget registration")
	}
	resumed := &Runner{store: store, runtime: runtime, budgets: shared, clock: hostedBudgetClock{}}
	if err = resumed.admitDelegationChild(t.Context(), turn, parent, delegation); err != nil {
		t.Fatal(err)
	}
	ledger, err := store.LoadBudget(t.Context(), turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ledger.View("").Usage.ChildRuns != 1 || ledger.View("").UnfinishedDescendants != 1 {
		t.Fatalf("replay charged twice or lost admission: %+v", ledger.View(""))
	}
	if !reflect.DeepEqual(admitted, ledger) {
		t.Fatal("Host replay rewrote the original Kernel admission")
	}
	if err = shared.project(t.Context(), ledger); err != nil {
		t.Fatal(err)
	}
}

func TestRegisteredButNeverCreatedChildIsNotReleasedByHostAfterTerminalParent(t *testing.T) {
	store, shared, request := hostedBudgetFixture(t, budget.Limits{MaxConcurrentDescendants: 2})
	runtime := shared.dependencies.Runtime
	if err := admitBudgetFixtureRun(t.Context(), shared, request.RunID); err != nil {
		t.Fatal(err)
	}
	runner := &Runner{store: store, runtime: runtime, budgets: shared, clock: hostedBudgetClock{}}
	turn, err := store.GetTurn(t.Context(), "hosted-budget-turn")
	if err != nil {
		t.Fatal(err)
	}
	parent := Invocation{ExecutionRefID: request.RunID}
	a := handoff.Delegation{ID: "owner", ChildRunID: "owner-run", NativeLocal: true, Status: handoff.StatusQueued}
	if err = runner.admitDelegationChild(t.Context(), turn, parent, a); err != nil {
		t.Fatal(err)
	}
	owner, err := createBudgetChildFixture(t.Context(), shared, a.ChildRunID, request.RunID, budget.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	orphan := handoff.Delegation{ID: "lost", ChildRunID: "never-created", Remote: true, Status: handoff.StatusQueued}
	// A historical opaque registration has no authoritative physical outcome.
	// It is intentionally not created as a local Run.
	coord := budget.Coordinator{Store: runtime.BudgetStore()}
	if _, err = coord.RegisterRun(t.Context(), turn.ID, orphan.ChildRunID, budget.RunBudget{ParentRunID: a.ChildRunID}); err != nil {
		t.Fatal(err)
	}
	if _, err = coord.Reserve(t.Context(), turn.ID, budget.Reservation{ID: "unknown-remote-model", RunID: orphan.ChildRunID,
		RequestHash: "original-opaque-request", Requested: budget.Usage{LLMCalls: 1}}, true); err != nil {
		t.Fatal(err)
	}
	if _, err = coord.Dispatch(t.Context(), turn.ID, "unknown-remote-model"); err != nil {
		t.Fatal(err)
	}
	ledger, err := store.LoadBudget(t.Context(), turn.ID)
	if err != nil || ledger.View("").UnfinishedDescendants != 2 {
		t.Fatalf("initial=%+v %v", ledger.View(""), err)
	}
	if _, err = runtime.Apply(t.Context(), owner.Run.ID, owner.Run.Revision, kernel.Mutation{Status: kernel.RunStatusFailed, State: owner.State, ErrorCode: "lost.parent"}); err != nil {
		t.Fatal(err)
	}
	before, err := runtime.BudgetStore().LoadBudget(t.Context(), turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	b := handoff.Delegation{ID: "replacement", ChildRunID: "replacement-run", Remote: true, Status: handoff.StatusQueued}
	if err = runner.admitDelegationChild(t.Context(), turn, parent, b); !errors.Is(err, budget.ErrUnmetered) {
		t.Fatalf("opaque execution obtained native accounting: %v", err)
	}
	ledger, err = store.LoadBudget(t.Context(), turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, ledger) || ledger.FinishedRuns[orphan.ChildRunID] || ledger.CancelledRuns[orphan.ChildRunID] ||
		ledger.View("").UnfinishedDescendants != 1 || ledger.View("").Usage.ChildRuns != 2 ||
		!ledger.View("").UnknownUsage || ledger.View("").Reserved.LLMCalls != 1 || ledger.View("").Usage.LLMCalls != 0 {
		t.Fatalf("Host invented an outcome for unknown external execution: %+v", ledger)
	}
	if _, err = runtime.Load(t.Context(), orphan.ChildRunID); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("opaque history manufactured a local Run: %v", err)
	}
}
