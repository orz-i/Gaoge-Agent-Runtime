package continuation_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/continuation"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	queuecore "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/queue"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

// A delegated child delivers one terminal fact to its original parent
// without replaying duplicate continuation queue entries.
func TestSchedulerEnqueuesOneOwningParentContinuation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		kind  runrelation.Kind
		owner string
	}{
		{"delegated_subagent", runrelation.KindDelegation, "subagent-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newSchedulerFixture(t)
			parent := createRun(t, fixture.runtime, "parent", "fixture")
			child := createRun(t, fixture.runtime, "child", "fixture")
			ensureRelation(t, fixture.relations, runrelation.Draft{ParentRunID: parent.Run.ID, ChildRunID: child.Run.ID, Kind: tc.kind, OwnerNodeID: tc.owner})
			completed := completeRun(t, fixture.runtime, child)
			for range 2 {
				if err := fixture.scheduler.Project(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			jobs := queuedJobs(t, fixture.delivery, 1)
			assertParentPayload(t, jobs[0], parent, completed)
		})
	}
}

func TestDispatcherRejectsDuplicateResumerRegistration(t *testing.T) {
	t.Parallel()
	runtime := newRuntime(t)
	resumer := &recordingResumer{}
	_, err := continuation.NewDispatcher(runtime, continuation.RegisterResumer(kernel.RunKind("echo"), resumer), continuation.RegisterResumer(kernel.RunKind("echo"), resumer))
	if !errors.Is(err, continuation.ErrInvalidInput) {
		t.Fatalf("duplicate resumer error = %v", err)
	}
}
func assertParentPayload(t *testing.T, job queuecore.Job, parent kernel.Snapshot, child kernel.Snapshot) {
	t.Helper()
	var payload continuation.Payload
	if err := json.Unmarshal(job.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.RunID != parent.Run.ID || payload.ExpectedRevision != parent.Run.Revision || payload.Trigger != continuation.TriggerChildTerminal || payload.SourceRunID != child.Run.ID || payload.SourceRevision != child.Run.Revision {
		t.Fatalf("payload = %#v", payload)
	}
}
func TestSchedulerProjectsUnknownWakeupAsGenericRunReady(t *testing.T) {
	t.Parallel()
	fixture := newSchedulerFixture(t)
	run := createRun(t, fixture.runtime, "generic-ready", kernel.RunKind("custom_feature"))
	committed, err := fixture.runtime.Apply(t.Context(), run.Run.ID, run.Run.Revision, kernel.Mutation{Status: kernel.RunStatusRunning, State: json.RawMessage(`{}`), Events: []kernel.EventDraft{{Type: "custom.autonomous_progress", Wakeup: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = fixture.scheduler.Project(t.Context()); err != nil {
		t.Fatal(err)
	}
	jobs := queuedJobs(t, fixture.delivery, 1)
	var payload continuation.Payload
	if err = json.Unmarshal(jobs[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.RunID != committed.Run.ID || payload.ExpectedRevision != committed.Run.Revision || payload.Trigger != continuation.TriggerRunReady || payload.SourceRevision != committed.Run.Revision {
		t.Fatalf("generic wakeup payload = %#v", payload)
	}
}
func TestSchedulerCoalescesBusinessPhaseWakeupsByRevisionAndGeneration(t *testing.T) {
	fixture := newSchedulerFixture(t)
	run := createRun(t, fixture.runtime, "one-native-wakeup", "fixture")
	early := fixedClock{}.Now().Add(time.Minute)
	late := early.Add(time.Minute)
	committed, err := fixture.runtime.Apply(t.Context(), run.Run.ID, run.Run.Revision, kernel.Mutation{
		Status: kernel.RunStatusRunning, State: json.RawMessage(`{}`), Events: []kernel.EventDraft{
			{Type: "agent.model_invocation.completed", Wakeup: true, WakeupAt: &late},
			{Type: "interaction.resolved", Wakeup: true, WakeupAt: &early},
			{Type: "agent.tool_wait_deadline", Wakeup: true, WakeupAt: &late, WakeupGeneration: 7},
			{Type: "agent.external_result_ready", Wakeup: true, WakeupAt: &early, WakeupGeneration: 7},
			{Type: "agent.other_wait", Wakeup: true, WakeupAt: &late, WakeupGeneration: 8},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = fixture.scheduler.Project(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	jobs := queuedJobs(t, fixture.delivery, 3)
	seen := map[uint64]bool{}
	for _, job := range jobs {
		var payload continuation.Payload
		if err = json.Unmarshal(job.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if seen[payload.WaitGeneration] || payload.RunID != run.Run.ID || payload.ExpectedRevision != committed.Run.Revision || payload.SourceRevision != committed.Run.Revision || payload.SourceRunID != run.Run.ID {
			t.Fatalf("duplicate or foreign wakeup: %+v", payload)
		}
		seen[payload.WaitGeneration] = true
		want := early
		if payload.WaitGeneration == 8 {
			want = late
		}
		if !job.AvailableAt.Equal(want) {
			t.Fatalf("wrong due time: %s want %s", job.AvailableAt, want)
		}
		if (payload.WaitGeneration == 0 && payload.Trigger != continuation.TriggerRunReady) || (payload.WaitGeneration != 0 && payload.Trigger != continuation.TriggerToolWait) {
			t.Fatalf("phase leaked into wakeup: %+v", payload)
		}
	}
	for _, gen := range []uint64{0, 7, 8} {
		if !seen[gen] {
			t.Fatalf("missing generation %d", gen)
		}
	}
}

func TestDispatcherSkipsPausedBudgetUntilExplicitGrantWakeup(t *testing.T) {
	t.Parallel()
	runtime := newRuntime(t)
	provider := &allowanceFixtureModel{}
	loop, err := agent.NewRunner(agent.Dependencies{Runtime: runtime, Model: provider})
	if err != nil {
		t.Fatal(err)
	}
	paused, err := loop.StartRun(t.Context(), agent.StartRequest{
		MaxModelOutputTokens: 128,
		ID:                   "pause-then-grant", Goal: "finish in a second activation", Actor: kernel.ActorRef{TenantID: "t", ActorID: "a"},
		Thread: kernel.ThreadRef{Kind: "test", ID: "allowance"}, CallAllowance: &agent.CallAllowance{LLMCalls: 1},
	})
	if err == nil && paused.Run.Status == kernel.RunStatusRunning {
		paused, err = loop.Resume(t.Context(), paused.Run.ID, paused.Run.Revision)
	}
	if err != nil || paused.Run.Status != kernel.RunStatusPausedBudget || provider.calls != 1 {
		t.Fatalf("Agent did not pause after one physical call: %+v %v calls=%d", paused.Run, err, provider.calls)
	}
	resumer := &recordingResumer{snapshot: paused}
	dispatcher, err := continuation.NewDispatcher(runtime, continuation.RegisterResumer(agent.RunKind, resumer))
	if err != nil {
		t.Fatal(err)
	}
	payload := continuation.Payload{RunID: paused.Run.ID, ExpectedRevision: paused.Run.Revision, Trigger: continuation.TriggerRunReady, SourceRunID: paused.Run.ID, SourceRevision: paused.Run.Revision}
	if err = dispatcher.Dispatch(t.Context(), payload); err != nil || resumer.calls != 0 {
		t.Fatalf("paused Run wakeup improperly dispatched: %d %v", resumer.calls, err)
	}
	renewed, err := loop.GrantCallAllowance(t.Context(), paused.Run.ID, paused.Run.Revision, agent.CallAllowance{LLMCalls: 1})
	if err != nil || provider.calls != 1 {
		t.Fatalf("allowance did not commit independently of dispatch: %v calls=%d", err, provider.calls)
	}
	payload.ExpectedRevision = renewed.Run.Revision
	payload.SourceRevision = renewed.Run.Revision
	resumer.snapshot = renewed
	if err = dispatcher.Dispatch(t.Context(), payload); err != nil || resumer.calls != 1 {
		t.Fatalf("granted Run did not dispatch: %d %v", resumer.calls, err)
	}
	if err = dispatcher.Dispatch(t.Context(), continuation.Payload{RunID: renewed.Run.ID, ExpectedRevision: paused.Run.Revision, Trigger: continuation.TriggerRunReady, SourceRunID: renewed.Run.ID, SourceRevision: paused.Run.Revision}); !errors.Is(err, kernel.ErrConflict) || resumer.calls != 1 {
		t.Fatalf("stale pause lost its unverified recovery fact or replayed: %d %v", resumer.calls, err)
	}
}

type allowanceFixtureModel struct{ calls int }

func (m *allowanceFixtureModel) Generate(context.Context, model.Request) (model.Response, error) {
	m.calls++
	return model.Response{Content: "first result", Continue: true}, nil
}

func TestWorkerClaimsDispatchesAndAcknowledges(t *testing.T) {
	t.Parallel()
	fixture := newWorkerFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := fixture.worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	assertWorkerDispatch(t, fixture)
	waitForCompletedJob(t, fixture.delivery, fixture.jobID)
	if err := fixture.worker.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}
func assertWorkerDispatch(t *testing.T, fixture workerFixture) {
	t.Helper()
	select {
	case received := <-fixture.handler.called:
		if received.RunID != fixture.payload.RunID {
			t.Fatalf("received = %#v", received)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not dispatch")
	}
}
func waitForCompletedJob(t *testing.T, delivery *queuecore.Memory, jobID string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		job, getErr := delivery.Get(t.Context(), jobID)
		if getErr != nil {
			t.Fatal(getErr)
		}
		if job.Status == queuecore.StatusCompleted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job was not acknowledged: %#v", job)
		}
		time.Sleep(time.Millisecond)
	}
}

type schedulerFixture struct {
	runtime   *kernel.Runtime
	store     *memory.Store
	relations *runrelation.Registry
	delivery  *queuecore.Memory
	scheduler *continuation.Scheduler
}

func newSchedulerFixture(t *testing.T) schedulerFixture {
	t.Helper()
	store := memory.NewStore()
	runtime := newRuntimeWithStore(t, store)
	relations, err := runrelation.New(memory.NewRunRelationStore(), fixedClock{})
	if err != nil {
		t.Fatal(err)
	}
	delivery := queuecore.NewMemory(queuecore.Dependencies{Clock: fixedClock{}})
	scheduler, err := continuation.NewScheduler(continuation.SchedulerDependencies{Outbox: store, Queue: delivery, Relations: relations, Runs: runtime, Clock: fixedClock{}, ProjectorID: "scheduler-test"})
	if err != nil {
		t.Fatal(err)
	}
	return schedulerFixture{runtime: runtime, store: store, relations: relations, delivery: delivery, scheduler: scheduler}
}
func ensureRelation(t *testing.T, relations *runrelation.Registry, draft runrelation.Draft) {
	t.Helper()
	if _, err := relations.Ensure(t.Context(), draft); err != nil {
		t.Fatal(err)
	}
}
func completeRun(t *testing.T, runtime *kernel.Runtime, child kernel.Snapshot) kernel.Snapshot {
	t.Helper()
	completed, err := runtime.Apply(t.Context(), child.Run.ID, child.Run.Revision, kernel.Mutation{Status: kernel.RunStatusCompleted, State: json.RawMessage(`{}`), Result: &kernel.Result{ContentType: "text", Content: json.RawMessage(`"done"`)}})
	if err != nil {
		t.Fatal(err)
	}
	return completed
}
func queuedJobs(t *testing.T, delivery *queuecore.Memory, count int) []queuecore.Job {
	t.Helper()
	jobs, err := delivery.List(t.Context(), continuation.QueueName, queuecore.StatusQueued)
	if err != nil || len(jobs) != count {
		t.Fatalf("jobs = %#v, error = %v", jobs, err)
	}
	return jobs
}

type workerFixture struct {
	delivery *queuecore.Memory
	handler  *recordingHandler
	worker   *continuation.Worker
	payload  continuation.Payload
	jobID    string
}

func newWorkerFixture(t *testing.T) workerFixture {
	t.Helper()
	delivery := queuecore.NewMemory(queuecore.Dependencies{})
	handler := &recordingHandler{called: make(chan continuation.Payload, 1)}
	worker, err := continuation.NewWorker(delivery, handler, continuation.WorkerOptions{WorkerID: "worker-test", PollInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	payload := continuation.Payload{SchemaVersion: continuation.SchemaVersion, RunID: "run-1", ExpectedRevision: 3, Trigger: continuation.TriggerRunReady, SourceRunID: "run-1", SourceRevision: 3}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	enqueued, err := delivery.Enqueue(t.Context(), queuecore.EnqueueRequest{Queue: continuation.QueueName, ClientJobID: "test-job", Kind: continuation.JobKind, Payload: encoded})
	if err != nil {
		t.Fatal(err)
	}
	return workerFixture{delivery: delivery, handler: handler, worker: worker, payload: payload, jobID: enqueued.Job.ID}
}
func newRuntime(t *testing.T) *kernel.Runtime {
	t.Helper()
	return newRuntimeWithStore(t, memory.NewStore())
}
func newRuntimeWithStore(t *testing.T, store kernel.Store) *kernel.Runtime {
	t.Helper()
	runtime, err := kernel.New(kernel.Dependencies{Store: store, Clock: fixedClock{}})
	if err != nil {
		t.Fatal(err)
	}
	return runtime
}
func createRun(t *testing.T, runtime *kernel.Runtime, id string, kind kernel.RunKind) kernel.Snapshot {
	t.Helper()
	snapshot, err := runtime.Create(t.Context(), kernel.CreateRequest{ID: id, Kind: kind, Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}, Thread: kernel.ThreadRef{Kind: "conversation", ID: "thread"}, Goal: "continue", State: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

type fixedClock struct{}

func (fixedClock) Now() time.Time {
	return time.Date(2026, 8, 8, 0, 0, 0, 0, time.UTC)
}

type recordingResumer struct {
	calls    int
	snapshot kernel.Snapshot
}

func (resumer *recordingResumer) Resume(_ context.Context, _ string, _ uint64) (kernel.Snapshot, error) {
	resumer.calls++
	return resumer.snapshot, nil
}

type recordingHandler struct {
	mu     sync.Mutex
	called chan continuation.Payload
	err    error
}

func (handler *recordingHandler) Dispatch(_ context.Context, payload continuation.Payload) error {
	handler.mu.Lock()
	defer handler.mu.Unlock()
	select {
	case handler.called <- payload:
	default:
	}
	return handler.err
}
