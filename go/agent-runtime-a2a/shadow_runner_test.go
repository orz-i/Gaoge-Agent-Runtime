package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
)

const (
	testShadowActorID    = "actor"
	testShadowTenantID   = "tenant"
	testShadowThreadKind = "conversation"
	testShadowThreadID   = "thread"
	testShadowRemoteURL  = "https://agent.example/a2a"
)

type shadowRemote struct {
	sent          SendRequest
	task          TaskSnapshot
	canceled      bool
	sendErr       error
	cancelErr     error
	cancelCalls   int
	cancelPending bool
}

func (remote *shadowRemote) SendMessage(_ context.Context, _ Discovery, request SendRequest) (Interaction, error) {
	remote.sent = request
	if remote.sendErr != nil {
		return Interaction{}, remote.sendErr
	}
	return Interaction{Task: cloneTaskSnapshot(&remote.task), Raw: append(json.RawMessage(nil), remote.task.Raw...)}, nil
}

func (remote *shadowRemote) GetTask(context.Context, Discovery, string) (TaskSnapshot, error) {
	return cloneTaskValue(remote.task), nil
}

func (remote *shadowRemote) CancelTask(context.Context, Discovery, string) (TaskSnapshot, error) {
	remote.cancelCalls++
	if remote.cancelErr != nil {
		return TaskSnapshot{}, remote.cancelErr
	}
	if remote.cancelPending {
		return cloneTaskValue(remote.task), nil
	}
	remote.canceled = true
	remote.task.State = "TASK_STATE_CANCELED"
	remote.task.Terminal = true
	remote.task.Raw = json.RawMessage(`{"id":"remote-1","contextId":"context-1","status":{"state":"TASK_STATE_CANCELED"}}`)
	return cloneTaskValue(remote.task), nil
}

func TestShadowRunnerSatisfiesHandoffWithoutA2AImportsInParent(t *testing.T) {
	t.Parallel()
	runtime := newShadowRuntime(t)
	remote := &shadowRemote{task: workingTask()}
	runner := newShadowRunner(t, runtime, remote)
	var _ handoff.ChildRunner = runner
	coordinator := newShadowCoordinator(t, runner)
	parent := newShadowParent(t, runtime)
	delegation := handoff.Delegation{Remote: true,
		ID: "delegation-1", MemberID: "a2a:remote-member", MemberRevision: "fixture-v1", ChildRunID: "a2a-child-1",
		Goal: "finish remotely", Status: handoff.StatusQueued,
	}
	started := startShadowDelegation(t, coordinator, parent, delegation)
	assertShadowRemoteRequest(t, remote, delegation)
	assertShadowChildRunning(t, runner, delegation.ChildRunID)
	pending, err := runtime.LoadEffect(t.Context(), "remote:"+delegation.ChildRunID)
	if err != nil || pending.Phase != kernel.EffectPending {
		t.Fatalf("original remote Start was not durably admitted: %+v %v", pending, err)
	}
	if _, err := runtime.Cancel(t.Context(), parent.Run.ID, parent.Run.Revision, "stop"); !errors.Is(err, kernel.ErrEffectPending) {
		t.Fatalf("local parent cancellation forged a remote ACK: %v", err)
	}
	remote.task = completedTask()
	assertShadowDelegationCompleted(t, coordinator, parent, started)
	completed, err := runtime.LoadEffect(t.Context(), pending.ID)
	if err != nil || completed.Phase != kernel.EffectConsumed || !json.Valid(completed.Outcome) {
		t.Fatalf("terminal peer outcome did not settle the original remote Start: %+v %v", completed, err)
	}
}

func TestShadowRunnerRejectsUnnegotiatedModelOutputCeilingBeforeEffects(t *testing.T) {
	t.Parallel()
	for _, ceiling := range []int64{-1, 256} {
		runtime := newShadowRuntime(t)
		remote := &shadowRemote{task: workingTask()}
		runner := newShadowRunner(t, runtime, remote)
		_, err := runner.StartRun(t.Context(), agent.StartRequest{
			ID: "unsupported-output-ceiling", Goal: "finish remotely", MaxModelOutputTokens: ceiling,
			Actor:  kernel.ActorRef{TenantID: testShadowTenantID, ActorID: testShadowActorID},
			Thread: kernel.ThreadRef{Kind: testShadowThreadKind, ID: testShadowThreadID},
		})
		if !errors.Is(err, ErrInvalidShadowRunner) || remote.sent.MessageID != "" {
			t.Fatalf("unsupported ceiling dispatched: ceiling=%d sent=%+v err=%v", ceiling, remote.sent, err)
		}
		if _, loadErr := runtime.Load(t.Context(), "unsupported-output-ceiling"); !errors.Is(loadErr, kernel.ErrNotFound) {
			t.Fatalf("unsupported ceiling created shadow: %v", loadErr)
		}
	}
}

func TestShadowRunnerExistingHandoffCannotAcquireModelOutputCeiling(t *testing.T) {
	t.Parallel()
	runtime := newShadowRuntime(t)
	remote := &shadowRemote{task: workingTask()}
	runner := newShadowRunner(t, runtime, remote)
	coordinator := newShadowCoordinator(t, runner)
	parent := newShadowParent(t, runtime)
	delegation := handoff.Delegation{Remote: true,
		ID: "existing-shadow", MemberID: "a2a:remote-member", MemberRevision: "fixture-v1", ChildRunID: "existing-shadow-child",
		Goal: "finish remotely", Status: handoff.StatusQueued,
	}
	started := startShadowDelegation(t, coordinator, parent, delegation)
	started.MaxModelOutputTokens = 256
	if projected, err := coordinator.StartOrLoad(t.Context(), parent, started); !errors.Is(err, handoff.ErrInvalidDelegation) || projected.ID != "" {
		t.Fatalf("existing unbounded shadow acquired a ceiling through Load: %+v %v", projected, err)
	}
	if projected, err := coordinator.Refresh(t.Context(), parent, started); !errors.Is(err, handoff.ErrInvalidDelegation) || projected.ID != "" {
		t.Fatalf("existing unbounded shadow acquired a ceiling through Refresh: %+v %v", projected, err)
	}
}

func newShadowCoordinator(t *testing.T, runner *ShadowRunner) *handoff.Coordinator {
	t.Helper()
	runner.targetID, runner.revision = "remote-member", "fixture-v1"
	coordinator, err := handoff.New(handoff.Config{Remote: handoff.ChildRunnerResolverFunc(func(context.Context, handoff.Delegation) (handoff.ChildRunner, error) { return runner, nil })})
	if err != nil {
		t.Fatal(err)
	}
	return coordinator
}

func startShadowDelegation(
	t *testing.T,
	coordinator *handoff.Coordinator,
	parent kernel.Snapshot,
	delegation handoff.Delegation,
) handoff.Delegation {
	t.Helper()
	started, err := coordinator.StartOrLoad(t.Context(), parent, delegation)
	if !errors.Is(err, handoff.ErrChildPending) || started.Status != handoff.StatusRunning {
		t.Fatalf("started=%#v err=%v", started, err)
	}
	return started
}

func assertShadowRemoteRequest(t *testing.T, remote *shadowRemote, delegation handoff.Delegation) {
	t.Helper()
	if remote.sent.MessageID != delegation.ChildRunID+":message" || remote.sent.Text != delegation.Goal {
		t.Fatalf("remote request = %#v", remote.sent)
	}
}

func assertShadowChildRunning(t *testing.T, runner *ShadowRunner, runID string) {
	t.Helper()
	child, err := runner.LoadRun(t.Context(), runID)
	if err != nil || child.Run.Kind != RunKind || child.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("child=%#v err=%v", child.Run, err)
	}
}

func assertShadowDelegationCompleted(t *testing.T, coordinator *handoff.Coordinator, parent kernel.Snapshot, started handoff.Delegation) {
	t.Helper()
	completed, err := coordinator.Refresh(t.Context(), parent, started)
	if err != nil || completed.Status != handoff.StatusCompleted || !json.Valid(completed.Result) {
		t.Fatalf("completed=%#v err=%v", completed, err)
	}
}

func TestShadowRunnerCancelProjectsRemoteTaskLocally(t *testing.T) {
	t.Parallel()
	runtime := newShadowRuntime(t)
	remote := &shadowRemote{task: workingTask()}
	runner := newShadowRunner(t, runtime, remote)
	started, err := runner.StartRun(t.Context(), shadowStartRequest("a2a-child-cancel"))
	if err != nil || started.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("started=%#v err=%v", started.Run, err)
	}
	canceled, err := runner.CancelRemote(t.Context(), started.Run.ID, shadowRevision(t, runner, started.Run.ID))
	if err != nil || canceled.Run.Status != kernel.RunStatusCancelled || !remote.canceled {
		t.Fatalf("canceled=%#v remote=%#v err=%v", canceled.Run, remote, err)
	}
}

func TestShadowRunnerMapsInputRequiredAndResumesRemoteTask(t *testing.T) {
	t.Parallel()
	runtime := newShadowRuntime(t)
	remote := &shadowRemote{task: inputRequiredTask()}
	runner := newShadowRunner(t, runtime, remote)
	started, err := runner.StartRun(t.Context(), shadowStartRequest("a2a-child-input"))
	if err != nil || started.Run.Status != kernel.RunStatusWaitingInput {
		t.Fatalf("started=%#v err=%v", started.Run, err)
	}
	remote.task = completedTask()
	completed, err := runner.ResumeRun(t.Context(), started.Run.ID, shadowRevision(t, runner, started.Run.ID), "approved")
	if err != nil || completed.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("completed=%#v err=%v", completed.Run, err)
	}
	if remote.sent.MessageID != started.Run.ID+":message:2" || remote.sent.TaskID != "remote-1" ||
		remote.sent.ContextID != "context-1" || remote.sent.Text != "approved" {
		t.Fatalf("resume request=%#v", remote.sent)
	}
}

func TestShadowRunnerCheckpointProjectsOnlyBoundedStatusMessageText(t *testing.T) {
	t.Parallel()
	runtime := newShadowRuntime(t)
	longText := strings.Repeat("x", 5000)
	remote := &shadowRemote{task: TaskSnapshot{
		ID: "remote-1", ContextID: "context-1", State: "TASK_STATE_INPUT_REQUIRED",
		StatusMessage: &MessageSnapshot{Parts: []ContentPart{
			{Kind: ContentPartText, Text: "Which quarter?"},
			{Kind: ContentPartData, Data: json.RawMessage(`{"secret":"opaque"}`)},
			{Kind: ContentPartURL, URL: "https://private.example"},
			{Kind: ContentPartText, Text: longText},
		}},
		Raw: json.RawMessage(`{"id":"remote-1","contextId":"context-1","status":{"state":"TASK_STATE_INPUT_REQUIRED"}}`),
	}}
	runner := newShadowRunner(t, runtime, remote)
	started, err := runner.StartRun(t.Context(), shadowStartRequest("a2a-child-input-prompt"))
	if err != nil || started.Run.Status != kernel.RunStatusWaitingInput || started.Checkpoint == nil {
		t.Fatalf("started=%#v err=%v", started.Run, err)
	}
	var payload struct {
		Prompt string `json:"prompt"`
	}
	if err = json.Unmarshal(started.Checkpoint.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(payload.Prompt, "Which quarter?\n") || len(payload.Prompt) != 4000 {
		t.Fatalf("prompt length=%d prefix=%q", len(payload.Prompt), payload.Prompt[:min(len(payload.Prompt), 40)])
	}
	if strings.Contains(payload.Prompt, "opaque") || strings.Contains(payload.Prompt, "private.example") {
		t.Fatalf("checkpoint prompt leaked non-text A2A content: %q", payload.Prompt)
	}
}

func TestShadowRunnerRefreshesAuthRequiredRunAfterRemoteCompletion(t *testing.T) {
	t.Parallel()
	runtime := newShadowRuntime(t)
	remote := &shadowRemote{task: authRequiredTask()}
	runner := newShadowRunner(t, runtime, remote)
	started, err := runner.StartRun(t.Context(), shadowStartRequest("a2a-child-auth"))
	if err != nil || started.Run.Status != kernel.RunStatusWaitingInput {
		t.Fatalf("started=%#v err=%v", started.Run, err)
	}
	remote.task = completedTask()
	completed, err := runner.LoadRun(t.Context(), started.Run.ID)
	if err != nil || completed.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("completed=%#v err=%v", completed.Run, err)
	}
}

func TestShadowRunnerUncertainResumeIsReadOnlyUntilRemoteTerminal(t *testing.T) {
	t.Parallel()
	runtime := newShadowRuntime(t)
	remote := &shadowRemote{task: inputRequiredTask()}
	runner := newShadowRunner(t, runtime, remote)
	started, err := runner.StartRun(t.Context(), shadowStartRequest("a2a-child-resume-unknown"))
	if err != nil {
		t.Fatal(err)
	}
	remote.sendErr = errors.New("temporary network failure")
	pending, err := runner.ResumeRun(t.Context(), started.Run.ID, shadowRevision(t, runner, started.Run.ID), "approved")
	if !errors.Is(err, ErrRemoteOutcomeUnknown) || pending.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("unknown resume was retriable: %+v err=%v", pending.Run, err)
	}
	originalMessageID := remote.sent.MessageID
	remote.sendErr = nil
	remote.task = completedTask()
	if _, err := runner.ResumeRun(t.Context(), started.Run.ID, shadowRevision(t, runner, started.Run.ID), "approved"); !errors.Is(err, ErrRemoteOutcomeUnknown) || remote.sent.MessageID != originalMessageID {
		t.Fatalf("unverified resume re-sent the original message: %q err=%v", remote.sent.MessageID, err)
	}
	completed, err := runner.LoadRun(t.Context(), started.Run.ID)
	if err != nil || completed.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("original remote terminal did not reconcile: %+v err=%v", completed.Run, err)
	}
}

func TestShadowRunnerUpdatesOneRemoteWaitKindWithoutInvalidTransition(t *testing.T) {
	t.Parallel()
	runtime := newShadowRuntime(t)
	remote := &shadowRemote{task: inputRequiredTask()}
	runner := newShadowRunner(t, runtime, remote)
	started, err := runner.StartRun(t.Context(), shadowStartRequest("a2a-child-wait-kind"))
	if err != nil {
		t.Fatal(err)
	}
	remote.task = authRequiredTask()
	updated, err := runner.LoadRun(t.Context(), started.Run.ID)
	if err != nil || updated.Run.Status != kernel.RunStatusWaitingInput || updated.Checkpoint == nil ||
		updated.Checkpoint.Kind != "a2a.auth" {
		t.Fatalf("updated=%#v err=%v", updated, err)
	}
}

func TestShadowRunnerDoesNotPersistTransportErrorDetails(t *testing.T) {
	t.Parallel()
	runtime := newShadowRuntime(t)
	remote := &shadowRemote{
		task: workingTask(), sendErr: errors.New("Bearer secret at https://private.example"),
	}
	runner := newShadowRunner(t, runtime, remote)
	failed, err := runner.StartRun(t.Context(), shadowStartRequest("a2a-child-transport-error"))
	if !errors.Is(err, ErrRemoteOutcomeUnknown) || failed.Run.Status != kernel.RunStatusRunning || failed.Run.ErrorCode != "" || failed.Run.ErrorDetail != "" {
		t.Fatalf("initial SendMessage transport ambiguity must remain unresolved: %+v err=%v", failed.Run, err)
	}
	// Unknown remote submission remains the exact same logical Run across
	// restarts, with the original first-party intent proof intact.
	still, loadErr := runner.LoadRun(t.Context(), failed.Run.ID)
	if !errors.Is(loadErr, ErrRemoteOutcomeUnknown) || still.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("unknown SendMessage incorrectly became a terminal result: %+v %v", still.Run, loadErr)
	}
	raw, marshalErr := json.Marshal(failed)
	if marshalErr != nil || strings.Contains(string(raw), "Bearer secret") || strings.Contains(string(raw), "private.example") {
		t.Fatalf("persisted transport detail: %s, err=%v", raw, marshalErr)
	}
}

func TestShadowRunnerFailsClosedWhenRemoteIdentityWasNeverPersisted(t *testing.T) {
	t.Parallel()
	runtime := newShadowRuntime(t)
	remote := &shadowRemote{task: workingTask()}
	runner := newShadowRunner(t, runtime, remote)
	state := runner.initialState("a2a-lost")
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	_, err = runtime.Create(t.Context(), kernel.CreateRequest{
		ID: "a2a-lost", Kind: RunKind,
		Actor:  kernel.ActorRef{TenantID: testShadowTenantID, ActorID: testShadowActorID},
		Thread: kernel.ThreadRef{Kind: testShadowThreadKind, ID: testShadowThreadID},
		Goal:   "recover", State: encoded,
	})
	if err != nil {
		t.Fatal(err)
	}
	failed, err := runner.LoadRun(t.Context(), "a2a-lost")
	if !errors.Is(err, ErrRemoteBindingChanged) || failed.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("unattested original shadow was not fenced: %#v err=%v", failed.Run, err)
	}
}

func newShadowRuntime(t *testing.T) *kernel.Runtime {
	t.Helper()
	runtime, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	return runtime
}

func newShadowRunner(t *testing.T, runtime *kernel.Runtime, remote *shadowRemote) *ShadowRunner {
	t.Helper()
	runner, err := NewShadowRunner(ShadowDependencies{AttestationKey: testA2AShadowKey(),
		Runtime: runtime, Client: remote,
		Discovery: Discovery{Descriptor: RemoteAgentDescriptor{
			Name: "remote-agent", PreferredURL: testShadowRemoteURL,
			ProtocolVersion: ProtocolVersion, ProtocolBinding: "HTTP+JSON",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

func newShadowParent(t *testing.T, runtime *kernel.Runtime) kernel.Snapshot {
	t.Helper()
	parent, err := runtime.Create(t.Context(), kernel.CreateRequest{
		// This opaque fixture is a custom parent, not a first-party Agent state.
		ID: "parent-1", Kind: "test.parent",
		Actor:  kernel.ActorRef{TenantID: testShadowTenantID, ActorID: testShadowActorID},
		Thread: kernel.ThreadRef{Kind: testShadowThreadKind, ID: testShadowThreadID},
		Goal:   "parent", State: json.RawMessage(`{"state":"parent"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	return parent
}

func shadowStartRequest(id string) agent.StartRequest {
	return agent.StartRequest{
		ID: id, Actor: kernel.ActorRef{TenantID: testShadowTenantID, ActorID: testShadowActorID},
		Thread: kernel.ThreadRef{Kind: testShadowThreadKind, ID: testShadowThreadID}, Goal: "remote goal",
	}
}

func workingTask() TaskSnapshot {
	return TaskSnapshot{
		ID: "remote-1", ContextID: "context-1", State: "TASK_STATE_WORKING",
		Raw: json.RawMessage(`{"id":"remote-1","contextId":"context-1","status":{"state":"TASK_STATE_WORKING"}}`),
	}
}

func completedTask() TaskSnapshot {
	return TaskSnapshot{
		ID: "remote-1", ContextID: "context-1", State: "TASK_STATE_COMPLETED", Terminal: true,
		Raw: json.RawMessage(`{"id":"remote-1","contextId":"context-1","status":{"state":"TASK_STATE_COMPLETED"}}`),
	}
}

func inputRequiredTask() TaskSnapshot {
	return TaskSnapshot{
		ID: "remote-1", ContextID: "context-1", State: "TASK_STATE_INPUT_REQUIRED",
		Raw: json.RawMessage(`{"id":"remote-1","contextId":"context-1","status":{"state":"TASK_STATE_INPUT_REQUIRED"}}`),
	}
}

func authRequiredTask() TaskSnapshot {
	return TaskSnapshot{
		ID: "remote-1", ContextID: "context-1", State: "TASK_STATE_AUTH_REQUIRED",
		Raw: json.RawMessage(`{"id":"remote-1","contextId":"context-1","status":{"state":"TASK_STATE_AUTH_REQUIRED"}}`),
	}
}

func cloneTaskSnapshot(task *TaskSnapshot) *TaskSnapshot {
	if task == nil {
		return nil
	}
	clone := cloneTaskValue(*task)
	return &clone
}

func cloneTaskValue(task TaskSnapshot) TaskSnapshot {
	task.Raw = append(json.RawMessage(nil), task.Raw...)
	return task
}

// Stable test-only A2A receipt key. Production Hosts must supply a private,
// stable secret and must never store that key in Kernel State.
func testA2AShadowKey() []byte {
	return []byte("test-only-not-production-a2a-shadow-attestation-key-v1")
}
