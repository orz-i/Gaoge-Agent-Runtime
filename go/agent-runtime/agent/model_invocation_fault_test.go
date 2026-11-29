package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	runtimemodel "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

var (
	errInjectedModelInvocationCrash = errors.New("injected model invocation crash")
	errRetryableProvider            = errors.New("retryable provider failure")
)

type rejectedInvocationModel struct {
	invocationRecordingModel
	rejections        int
	code              string
	t                 *testing.T
	empty             bool
	repair            string
	missingPhysicalID bool
}

func (provider *rejectedInvocationModel) Generate(ctx context.Context, request runtimemodel.Request) (runtimemodel.Response, error) {
	response, _ := provider.invocationRecordingModel.Generate(ctx, request)
	if provider.missingPhysicalID && len(provider.callsCopy()) <= provider.rejections {
		response.ResponseID = ""
	}
	if len(provider.callsCopy()) > 1 && (len(request.Tools) != 0 || request.RequireToolCall || request.HostedToolCallLimit == nil || *request.HostedToolCallLimit != 0) {
		provider.t.Fatal("terminal repair regained tool execution authority")
	}
	if len(provider.callsCopy()) <= provider.rejections {
		if provider.empty {
			response.Content = ""
			return response, nil
		}
		response.Content = "rejected candidate"
		response.ToolCalls = []tools.Call{{ID: "forbidden", ToolKey: "not.authorized", Arguments: []byte(`{}`)}}
		return response, runtimemodel.NewResponseRejectedError(runtimemodel.NewClassifiedError(errDomainRejected, provider.code))
	}
	switch provider.repair {
	case "pause":
		response.Continue = true
	case "local":
		response.ToolCalls = []tools.Call{{ID: "repair-tool", ToolKey: manifestToolKey, Arguments: []byte(`{}`)}}
	case "native":
		response.HostedToolCalls = []runtimemodel.HostedToolCall{{ID: "repair-native", ToolKey: "native.search", Status: "completed"}}
	}
	return response, nil
}

func (provider *rejectedInvocationModel) GenerateStream(ctx context.Context, request runtimemodel.Request, _ runtimemodel.StreamSink) (runtimemodel.Response, error) {
	return provider.Generate(ctx, request)
}

func TestModelInvocationKnownRejectionHasOneToolFreeTerminalRepair(t *testing.T) {
	for _, test := range []struct {
		name, code                      string
		repair                          string
		rejections, maxCalls, wantCalls int
		completed                       bool
		policy                          bool
		empty, required                 bool
	}{
		{name: "repair", rejections: 1, maxCalls: 4, wantCalls: 2, completed: true},
		{name: "repeat_violation", rejections: 3, maxCalls: 4, wantCalls: 2},
		{name: "no_remaining_calls", rejections: 1, maxCalls: 1, wantCalls: 1},
		{name: "persistence_failure", code: "model.post_generation_failed", rejections: 1, maxCalls: 4, wantCalls: 1},
		{name: "repeated_completion_policy", maxCalls: 4, wantCalls: 2, policy: true},
		{name: "empty_completed_response", rejections: 1, maxCalls: 4, wantCalls: 2, completed: true, empty: true},
		{name: "repair_cannot_bypass_required_tool", rejections: 1, maxCalls: 4, wantCalls: 2, required: true},
		{name: "repair_cannot_pause", rejections: 1, maxCalls: 4, wantCalls: 2, repair: "pause"},
		{name: "repair_cannot_execute_local_tool", rejections: 1, maxCalls: 4, wantCalls: 2, repair: "local"},
		{name: "repair_cannot_execute_native_tool", rejections: 1, maxCalls: 4, wantCalls: 2, repair: "native"},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider := &rejectedInvocationModel{t: t, rejections: test.rejections, code: test.code, empty: test.empty, repair: test.repair}
			runtime := newModelInvocationRuntime(t, memory.NewStore())
			registry := mustRegistry(t, []tools.Registration{{Definition: tools.Definition{Key: manifestToolKey, Name: manifestToolName, InputSchema: []byte(`{"type":"object"}`)}, Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
				t.Fatal("rejected local tool executed")
				return tools.ExecutionResult{}, nil
			})}})
			dependencies := agent.Dependencies{Runtime: runtime, Model: provider, Catalog: registry, Executor: registry}
			if test.policy {
				dependencies.CompletionPolicies = []agent.CompletionPolicy{correctingCompletionPolicy{}}
			}
			runner, err := agent.NewRunner(dependencies)
			if err != nil {
				t.Fatal(err)
			}
			request := startRequest("rejected-"+test.name, "request-"+test.name, "finish from evidence", manifestToolKey)
			request.Limits.MaxLLMCalls = test.maxCalls
			if test.required {
				request.RequiredToolKeys = []string{manifestToolKey}
			}
			snapshot, callErr := runner.StartRun(t.Context(), request)
			if test.completed && callErr != nil {
				t.Fatal(callErr)
			}
			if (snapshot.Run.Status == kernel.RunStatusCompleted) != test.completed || len(provider.callsCopy()) != test.wantCalls {
				t.Fatalf("status=%s calls=%d err=%v", snapshot.Run.Status, len(provider.callsCopy()), callErr)
			}
			view := mustModelInvocationView(t, mustLoadModelInvocationRun(t, runtime, snapshot.Run.ID))
			if view.Budget.Usage.LLMCalls != test.wantCalls || view.Budget.Usage.TotalTokens != int64(test.wantCalls*10) || view.Budget.Usage.ToolCalls != 0 {
				t.Fatalf("known completion usage lost: %+v", view.Budget.Usage)
			}
			for _, invocation := range view.ModelInvocations {
				response, receiptErr := agent.ReadModelResponse(t.Context(), runtime, invocation)
				if receiptErr != nil || invocation.Status != agent.ModelInvocationConsumed || invocation.CompletedAt == nil || invocation.ConsumedAt == nil || response.Usage == nil {
					t.Fatalf("known completion left pending: %+v", invocation)
				}
				effect, loadErr := runtime.LoadEffect(t.Context(), invocation.ID)
				if loadErr != nil || effect.Phase != kernel.EffectConsumed {
					t.Fatalf("known response left an Effect open: %+v %v", effect, loadErr)
				}
				if invocation.ErrorCode != "" && (response.Content != "" ||
					len(response.ToolCalls) != 0 || len(response.HostedToolCalls) != 0 ||
					len(response.Artifacts) != 0 || len(response.Citations) != 0 ||
					response.ProviderReplay != nil || response.Refused ||
					response.Continue) {
					t.Fatalf("rejected model payload persisted into durable completion receipt: %+v", response)
				}
			}
			if test.rejections > 0 && view.ModelInvocations[0].ErrorCode == "" {
				t.Fatal("rejected receipt was persisted as accepted")
			}
		})
	}
}

// A named Provider's typed post-generation rejection does not prove a
// completed, billable physical response unless it includes an exact
// Provider-owned response ID. Never invent/charge an ID-less completion.
func TestNamedRejectedResponseWithoutPhysicalIDIsNotBillable(t *testing.T) {
	provider := &rejectedInvocationModel{t: t, rejections: 1, missingPhysicalID: true}
	base := memory.NewStore()
	runner := newModelInvocationRunner(t, base, provider)
	result, err := runner.StartRun(t.Context(), startRequest(
		"idless-rejection", "idless-rejection-req", "finish from evidence",
	))
	if !errors.Is(err, agent.ErrInvalidModelResponse) || !errors.Is(err, agent.ErrModelOutcomeUnknown) || result.Run.Status != kernel.RunStatusRunning ||
		len(provider.callsCopy()) != 1 {
		t.Fatalf("unproved completed rejection proceeded: run=%+v err=%v calls=%d",
			result.Run, err, len(provider.callsCopy()))
	}
	runtime := newModelInvocationRuntime(t, base)
	state := mustModelInvocationView(t, mustLoadModelInvocationRun(t, runtime, result.Run.ID))
	if state.Budget.Usage.LLMCalls != 0 || state.Budget.Usage.InputTokens != 0 ||
		state.Budget.Usage.OutputTokens != 0 || len(state.ModelInvocations) != 1 ||
		state.ModelInvocations[0].Status != agent.ModelInvocationPending ||
		state.ModelInvocations[0].ProviderResponseID != "" {
		t.Fatalf("ID-less unverified completion was persisted/billed: budget=%+v invocations=%+v",
			state.Budget.Usage, state.ModelInvocations)
	}
	assertPendingModelEffect(t, runtime, state.ModelInvocations[0])
}

func TestModelTerminalRepairBoundSurvivesRestart(t *testing.T) {
	for _, rejections := range []int{1, 3} {
		t.Run(fmt.Sprint(rejections), func(t *testing.T) {
			base := memory.NewStore()
			faults := &modelInvocationFaultStore{Store: base, eventType: "agent.completion_corrected", afterCommit: true, blockReadback: true}
			provider := &rejectedInvocationModel{t: t, rejections: rejections}
			runner := newModelInvocationRunner(t, faults, provider)
			_, err := runner.StartRun(t.Context(), startRequest("repair-restart", "repair-request", "finish"))
			if !errors.Is(err, errInjectedModelInvocationCrash) {
				t.Fatalf("correction commit failure = %v", err)
			}
			runtime := newModelInvocationRuntime(t, base)
			pending := mustLoadModelInvocationRun(t, runtime, "repair-restart")
			restarted := newModelInvocationRunnerWithClock(t, runtime, provider, modelInvocationClock{offset: 3 * time.Minute})
			final, err := restarted.Resume(t.Context(), pending.Run.ID, pending.Run.Revision)
			wantCompleted := rejections == 1
			if (final.Run.Status == kernel.RunStatusCompleted) != wantCompleted || len(provider.callsCopy()) != 2 || (err == nil) != wantCompleted {
				t.Fatalf("repair reset across restart: status=%s calls=%d err=%v", final.Run.Status, len(provider.callsCopy()), err)
			}
		})
	}
}

func TestModelInvocationRecoversCrashAfterPendingCommitBeforeProviderCall(t *testing.T) {
	t.Parallel()
	base := memory.NewStore()
	faults := &modelInvocationFaultStore{
		Store: base, eventType: "agent.model_invocation.pending", afterCommit: true, blockReadback: true,
	}
	provider := &invocationRecordingModel{}
	runner := newModelInvocationRunner(t, faults, provider)
	request := startRequest("model-before-call", "req-before-call", "answer")
	request.MaxModelOutputTokens = 64
	_, err := runner.StartRun(t.Context(), request)
	if !errors.Is(err, errInjectedModelInvocationCrash) {
		t.Fatalf("start error = %v", err)
	}
	if calls := provider.callsCopy(); len(calls) != 0 {
		t.Fatalf("provider called before pending intent recovery: %#v", calls)
	}

	runtime := newModelInvocationRuntime(t, base)
	pending := mustLoadModelInvocationRun(t, runtime, "model-before-call")
	assertInvocationState(t, pending, agent.ModelInvocationPending, 0)
	restarted := newModelInvocationRunnerWithClock(
		t, runtime, provider, modelInvocationClock{offset: 3 * time.Minute},
	)
	completed, err := restarted.Resume(t.Context(), pending.Run.ID, pending.Run.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if completed.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("status = %s", completed.Run.Status)
	}
	calls := provider.callsCopy()
	if len(calls) != 1 || calls[0].InvocationID == "" || calls[0].MaxOutputTokens != 64 {
		t.Fatalf("recovered provider calls = %#v", calls)
	}
	view := mustModelInvocationView(t, completed)
	if view.MaxModelOutputTokens != 64 {
		t.Fatal("Run sampling ceiling lost on pending-intent recovery")
	}
	assertConsumedInvocation(t, runtime, view, calls[0].InvocationID)
	if view.Budget.Usage.LLMCalls != 1 || view.Budget.Usage.InputTokens != 7 ||
		view.Budget.Usage.OutputTokens != 3 || view.Budget.Usage.TotalTokens != 10 ||
		view.Budget.Usage.ReasoningTokens != 2 {
		t.Fatalf("receipt usage was not consumed exactly once: %#v", view.Budget.Usage)
	}
}

func TestModelInvocationDoesNotSendAfterLostDispatchAdmissionACK(t *testing.T) {
	t.Parallel()
	base := memory.NewStore()
	faults := &modelInvocationFaultStore{
		Store: base, eventType: "agent.model_invocation.dispatch_intent", afterCommit: true,
	}
	provider := &invocationRecordingModel{}
	runner := newModelInvocationRunner(t, faults, provider)
	_, err := runner.StartRun(t.Context(), startRequest("model-after-claim", "req-after-claim", "answer"))
	if !errors.Is(err, errInjectedModelInvocationCrash) {
		t.Fatalf("start error = %v", err)
	}
	if calls := provider.callsCopy(); len(calls) != 0 {
		t.Fatalf("provider called after lost admission ACK: %#v", calls)
	}

	runtime := newModelInvocationRuntime(t, base)
	pending := mustLoadModelInvocationRun(t, runtime, "model-after-claim")
	assertInvocationState(t, pending, agent.ModelInvocationPending, 0)
	effect, err := runtime.LoadEffect(t.Context(), pending.Run.Frontier)
	if err != nil || effect.Kind != "model" || effect.Phase != kernel.EffectPending {
		t.Fatalf("lost ACK erased original Effect: %+v %v", effect, err)
	}
	restarted := newModelInvocationRunnerWithClock(
		t, runtime, provider, modelInvocationClock{offset: 3 * time.Minute},
	)
	if _, err = restarted.Resume(t.Context(), pending.Run.ID, pending.Run.Revision); !errors.Is(err, agent.ErrModelOutcomeUnknown) ||
		len(provider.callsCopy()) != 0 {
		t.Fatalf("unknown dispatch ACK authorized a send: %v", err)
	}
}

func TestModelInvocationRecoversCrashAfterProviderResponseBeforeReceipt(t *testing.T) {
	t.Parallel()
	base := memory.NewStore()
	faults := &modelInvocationFaultStore{
		Store: base, eventType: "agent.model_invocation.completed", afterCommit: false,
	}
	provider := &invocationRecordingModel{}
	runner := newModelInvocationRunner(t, faults, provider)
	_, err := runner.StartRun(t.Context(), startRequest("model-before-receipt", "req-before-receipt", "answer"))
	if !errors.Is(err, errInjectedModelInvocationCrash) {
		t.Fatalf("start error = %v", err)
	}
	firstCalls := provider.callsCopy()
	if len(firstCalls) != 1 || firstCalls[0].InvocationID == "" {
		t.Fatalf("first provider calls = %#v", firstCalls)
	}

	runtime := newModelInvocationRuntime(t, base)
	pending := mustLoadModelInvocationRun(t, runtime, "model-before-receipt")
	assertInvocationState(t, pending, agent.ModelInvocationPending, 0)
	restarted := newModelInvocationRunnerWithClock(
		t, runtime, provider, modelInvocationClock{offset: 3 * time.Minute},
	)
	_, err = restarted.Resume(t.Context(), pending.Run.ID, pending.Run.Revision)
	if !errors.Is(err, agent.ErrModelOutcomeUnknown) || len(provider.callsCopy()) != 1 {
		t.Fatalf("unreceipted physical response replayed: %v calls=%d", err, len(provider.callsCopy()))
	}
	after := mustLoadModelInvocationRun(t, runtime, pending.Run.ID)
	if after.Run.Revision != pending.Run.Revision || string(after.State) != string(pending.State) {
		t.Fatal("unknown original attempt mutated")
	}

}

func TestModelInvocationRecoversCrashAfterReceiptBeforeConsumption(t *testing.T) {
	t.Parallel()
	base := memory.NewStore()
	faults := &modelInvocationFaultStore{
		Store: base, eventType: "agent.model_invocation.completed", afterCommit: true, blockReadback: true,
	}
	provider := &invocationRecordingModel{}
	runner := newModelInvocationRunner(t, faults, provider)
	request := startRequest("model-after-receipt", "req-after-receipt", "answer")
	request.MaxModelOutputTokens = 64
	_, err := runner.StartRun(t.Context(), request)
	if !errors.Is(err, errInjectedModelInvocationCrash) {
		t.Fatalf("start error = %v", err)
	}
	calls := provider.callsCopy()
	if len(calls) != 1 {
		t.Fatalf("provider calls = %#v", calls)
	}

	runtime := newModelInvocationRuntime(t, base)
	receipt := mustLoadModelInvocationRun(t, runtime, "model-after-receipt")
	assertInvocationState(t, receipt, agent.ModelInvocationCompleted, 0)
	var state struct {
		ModelInvocations []map[string]json.RawMessage `json:"modelInvocations"`
	}
	if err := json.Unmarshal(receipt.State, &state); err != nil || len(state.ModelInvocations) != 1 {
		t.Fatalf("could not inspect durable model metadata: %v", err)
	}
	if _, duplicated := state.ModelInvocations[0]["response"]; duplicated {
		t.Fatal("Run state duplicated the original Model Effect outcome")
	}
	effect, err := runtime.LoadEffect(t.Context(), calls[0].InvocationID)
	if err != nil || effect.Phase != kernel.EffectRecorded || !json.Valid(effect.Outcome) {
		t.Fatalf("completion did not retain its original Effect: %+v %v", effect, err)
	}
	restarted := newModelInvocationRunnerWithClock(
		t, runtime, provider, modelInvocationClock{offset: 3 * time.Minute},
	)
	completed, err := restarted.Resume(t.Context(), receipt.Run.ID, receipt.Run.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(provider.callsCopy()); got != 1 {
		t.Fatalf("durable receipt caused provider replay: calls=%d", got)
	}
	view := mustModelInvocationView(t, completed)
	if view.MaxModelOutputTokens != 64 || calls[0].MaxOutputTokens != 64 {
		t.Fatal("Run sampling ceiling lost on completed-receipt recovery")
	}
	assertConsumedInvocation(t, runtime, view, calls[0].InvocationID)
}

func TestModelInvocationDuplicateExecutionConsumesOneLogicalReceipt(t *testing.T) {
	t.Parallel()
	base := memory.NewStore()
	faults := &modelInvocationFaultStore{
		Store: base, eventType: "agent.model_invocation.pending", afterCommit: true, blockReadback: true,
	}
	provider := newBlockingInvocationModel()
	release := sync.OnceFunc(func() { close(provider.release) })
	defer release()
	preparing := newModelInvocationRunner(t, faults, provider)
	_, err := preparing.StartRun(t.Context(), startRequest("model-duplicate", "req-duplicate", "answer"))
	if !errors.Is(err, errInjectedModelInvocationCrash) {
		t.Fatalf("prepare error = %v", err)
	}
	runtime := newModelInvocationRuntime(t, base)
	pending := mustLoadModelInvocationRun(t, runtime, "model-duplicate")

	runnerA := newModelInvocationRunnerWithRuntime(t, runtime, provider)
	runnerB := newModelInvocationRunnerWithRuntime(t, runtime, provider)
	type resumeResult struct {
		snapshot kernel.Snapshot
		err      error
	}
	results := make(chan resumeResult, 1)
	go func() {
		snapshot, resumeErr := runnerA.Resume(context.Background(), pending.Run.ID, pending.Run.Revision)
		results <- resumeResult{snapshot: snapshot, err: resumeErr}
	}()
	select {
	case <-provider.entered:
	case <-time.After(time.Second):
		t.Fatal("first duplicate execution did not reach provider")
	}
	_, secondErr := runnerB.Resume(t.Context(), pending.Run.ID, pending.Run.Revision)
	if !errors.Is(secondErr, kernel.ErrConflict) {
		t.Fatalf("second duplicate execution error = %v", secondErr)
	}
	release()
	first := <-results
	if first.err != nil {
		t.Fatalf("winning duplicate execution failed: %v", first.err)
	}
	calls := provider.callsCopy()
	if len(calls) != 1 || calls[0].InvocationID == "" {
		t.Fatalf("execution lease did not suppress duplicate provider call: %#v", calls)
	}
	final := mustLoadModelInvocationRun(t, runtime, pending.Run.ID)
	if final.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("final status = %s", final.Run.Status)
	}
	view := mustModelInvocationView(t, final)
	assertConsumedInvocation(t, runtime, view, calls[0].InvocationID)
}

func TestModelInvocationRetryableProviderErrorReusesPendingIntent(t *testing.T) {
	t.Parallel()
	base := memory.NewStore()
	runtime := newModelInvocationRuntime(t, base)
	provider := &retryableInvocationModel{}
	runner := newModelInvocationRunnerWithRuntime(t, runtime, provider)
	pending, err := runner.StartRun(t.Context(), startRequest("model-retryable", "req-retryable", "answer"))
	if !errors.Is(err, errRetryableProvider) {
		t.Fatalf("start error = %v", err)
	}
	if pending.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("retryable provider error made run terminal: %s", pending.Run.Status)
	}
	assertInvocationState(t, pending, agent.ModelInvocationPending, 0)
	due := newModelInvocationRunnerWithClock(t, runtime, provider, modelInvocationClock{offset: 3 * time.Minute})
	_, err = due.Resume(t.Context(), pending.Run.ID, pending.Run.Revision)
	if !errors.Is(err, agent.ErrModelOutcomeUnknown) || len(provider.callsCopy()) != 1 {
		t.Fatalf("retryable error is not no-effect proof: %v", err)
	}
	after := mustLoadModelInvocationRun(t, runtime, pending.Run.ID)
	if after.Run.Revision != pending.Run.Revision || string(after.State) != string(pending.State) {
		t.Fatal("unknown retry mutated original attempt")
	}

}

func TestModelInvocationPersistsStreamingResponseMetadata(t *testing.T) {
	t.Parallel()
	base := memory.NewStore()
	runtime := newModelInvocationRuntime(t, base)
	provider := &streamingInvocationModel{}
	runner := newModelInvocationRunnerWithRuntime(t, runtime, provider)
	completed, err := runner.StartRun(t.Context(), startRequest("model-stream-metadata", "req-stream", "answer"))
	if err != nil {
		t.Fatal(err)
	}
	view := mustModelInvocationView(t, completed)
	if len(view.ModelInvocations) != 1 {
		t.Fatalf("model invocations = %#v", view.ModelInvocations)
	}
	invocation := view.ModelInvocations[0]
	response, receiptErr := agent.ReadModelResponse(t.Context(), runtime, invocation)
	if receiptErr != nil || invocation.Provider != "fault-test-provider" || invocation.ProviderResponseID != "resp_stream_1" ||
		response.ResponseID != "resp_stream_1" || response.Usage == nil ||
		response.Usage.InputTokens != 7 || response.Usage.OutputTokens != 3 {
		t.Fatalf("durable provider metadata = %#v", invocation)
	}
	if invocation.RequestHash == "" || invocation.SourceRevision == 0 || invocation.CreatedAt.IsZero() ||
		invocation.CompletedAt == nil || invocation.ConsumedAt == nil {
		t.Fatalf("durable invocation identity/timestamps = %#v", invocation)
	}
}

type modelInvocationFaultStore struct {
	kernel.Store
	mu            sync.Mutex
	eventType     string
	afterCommit   bool
	blockReadback bool
	failed        bool
}

func (store *modelInvocationFaultStore) Load(ctx context.Context, id string) (kernel.Snapshot, error) {
	store.mu.Lock()
	blocked := store.blockReadback && store.failed
	store.mu.Unlock()
	if blocked {
		return kernel.Snapshot{}, errInjectedModelInvocationCrash
	}
	return store.Store.Load(ctx, id)
}

func (store *modelInvocationFaultStore) Commit(ctx context.Context, id string, rev uint64, mutation kernel.StoreMutation, authority kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	store.mu.Lock()
	fault := !store.failed && mutationHasEvent(mutation.Events, store.eventType)
	if fault {
		store.failed = true
	}
	store.mu.Unlock()
	if fault && !store.afterCommit {
		return kernel.Snapshot{}, false, errInjectedModelInvocationCrash
	}
	next, revoked, err := store.Store.Commit(ctx, id, rev, mutation, authority)
	if fault && err == nil {
		return kernel.Snapshot{}, false, errInjectedModelInvocationCrash
	}
	return next, revoked, err
}

func mutationHasEvent(events []kernel.EventDraft, eventType string) bool {
	for _, event := range events {
		if event.Type == eventType {
			return true
		}
	}
	return false
}

type invocationRecordingModel struct {
	mu    sync.Mutex
	calls []runtimemodel.Request
}

func (provider *invocationRecordingModel) ProviderName() string { return "fault-test-provider" }

// Pure fixture binding identity: all reused instances target the same
// synthetic Provider. Explicit negative cases use a changed fingerprint.
func (*invocationRecordingModel) BindingFingerprintForRequest(runtimemodel.Request) string {
	return strings.Repeat("a", 64)
}

func (provider *invocationRecordingModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	provider.mu.Lock()
	provider.calls = append(provider.calls, runtimemodel.CloneRequest(request))
	provider.mu.Unlock()
	// One logical invocation has a stable physical response identity across
	// recovery, but distinct invocations must not reuse an already billed ID.
	return runtimemodel.Response{
		Content: "done", ResponseID: "resp_" + request.InvocationID,
		Usage: &runtimemodel.Usage{InputTokens: 7, OutputTokens: 3, ReasoningTokens: 2},
	}, nil
}

func (provider *invocationRecordingModel) callsCopy() []runtimemodel.Request {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	result := make([]runtimemodel.Request, len(provider.calls))
	for index, request := range provider.calls {
		result[index] = runtimemodel.CloneRequest(request)
	}
	return result
}

type blockingInvocationModel struct {
	invocationRecordingModel
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newBlockingInvocationModel() *blockingInvocationModel {
	return &blockingInvocationModel{entered: make(chan struct{}), release: make(chan struct{})}
}

func (provider *blockingInvocationModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	provider.mu.Lock()
	provider.calls = append(provider.calls, runtimemodel.CloneRequest(request))
	provider.mu.Unlock()
	provider.once.Do(func() { close(provider.entered) })
	<-provider.release
	return runtimemodel.Response{Content: "done", ResponseID: "resp_duplicate"}, nil
}

type retryableInvocationModel struct {
	invocationRecordingModel
}

func (provider *retryableInvocationModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	provider.mu.Lock()
	provider.calls = append(provider.calls, runtimemodel.CloneRequest(request))
	count := len(provider.calls)
	provider.mu.Unlock()
	if count == 1 {
		return runtimemodel.Response{}, runtimemodel.NewRetryableError(errRetryableProvider)
	}
	return runtimemodel.Response{Content: "done", ResponseID: "resp_retry"}, nil
}

type streamingInvocationModel struct{}

func (*streamingInvocationModel) ProviderName() string { return "fault-test-provider" }
func (*streamingInvocationModel) BindingFingerprintForRequest(runtimemodel.Request) string {
	return strings.Repeat("a", 64)
}

func (*streamingInvocationModel) Generate(
	context.Context,
	runtimemodel.Request,
) (runtimemodel.Response, error) {
	return runtimemodel.Response{}, errors.New("streaming provider used unary path")
}

func (*streamingInvocationModel) GenerateStream(
	_ context.Context,
	_ runtimemodel.Request,
	emit func(runtimemodel.StreamEvent) error,
) (runtimemodel.Response, error) {
	if err := emit(runtimemodel.StreamEvent{
		ResponseID: "resp_stream_1",
		Usage:      &runtimemodel.Usage{InputTokens: 7, OutputTokens: 3},
	}); err != nil {
		return runtimemodel.Response{}, err
	}
	return runtimemodel.Response{Content: "done"}, nil
}

type modelInvocationClock struct {
	offset time.Duration
}

func (clock modelInvocationClock) Now() time.Time {
	return time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC).Add(clock.offset)
}

func newModelInvocationRuntime(t *testing.T, store kernel.Store) *kernel.Runtime {
	t.Helper()
	runtime, err := kernel.New(kernel.Dependencies{Store: store, Clock: modelInvocationClock{}})
	if err != nil {
		t.Fatal(err)
	}
	return runtime
}

func newModelInvocationRunner(t *testing.T, store kernel.Store, provider runtimemodel.Client) *agent.Runner {
	t.Helper()
	return newModelInvocationRunnerWithRuntime(t, newModelInvocationRuntime(t, store), provider)
}

func newModelInvocationRunnerWithRuntime(
	t *testing.T,
	runtime *kernel.Runtime,
	provider runtimemodel.Client,
) *agent.Runner {
	t.Helper()
	return newModelInvocationRunnerWithClock(t, runtime, provider, modelInvocationClock{})
}

func newModelInvocationRunnerWithClock(
	t *testing.T,
	runtime *kernel.Runtime,
	provider runtimemodel.Client,
	clock kernel.Clock,
) *agent.Runner {
	t.Helper()
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: runtime, Model: provider, Clock: clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

func mustLoadModelInvocationRun(t *testing.T, runtime *kernel.Runtime, runID string) kernel.Snapshot {
	t.Helper()
	snapshot, err := runtime.Load(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func mustModelInvocationView(t *testing.T, snapshot kernel.Snapshot) agent.View {
	t.Helper()
	view, err := agent.ViewState(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func assertInvocationState(
	t *testing.T,
	snapshot kernel.Snapshot,
	status agent.ModelInvocationStatus,
	llmCalls int,
) {
	t.Helper()
	view := mustModelInvocationView(t, snapshot)
	if view.Budget.Usage.LLMCalls != llmCalls || len(view.ModelInvocations) != 1 ||
		view.ModelInvocations[0].Status != status || view.ModelInvocations[0].ID == "" ||
		view.ModelInvocations[0].RequestHash == "" {
		t.Fatalf("model invocation view = %#v", view)
	}
}

func assertConsumedInvocation(t *testing.T, runtime *kernel.Runtime, view agent.View, invocationID string) {
	t.Helper()
	if view.Budget.Usage.LLMCalls != 1 || len(view.ModelInvocations) != 1 {
		t.Fatalf("consumed invocation view = %#v", view)
	}
	invocation := view.ModelInvocations[0]
	response, err := agent.ReadModelResponse(t.Context(), runtime, invocation)
	if err != nil || invocation.ID != invocationID || invocation.Status != agent.ModelInvocationConsumed ||
		invocation.CompletedAt == nil || invocation.ConsumedAt == nil || response.Content != "done" {
		t.Fatalf("consumed invocation = %#v", invocation)
	}
}

func assertPendingModelEffect(t *testing.T, runtime *kernel.Runtime, invocation agent.ModelInvocation) {
	t.Helper()
	effect, err := runtime.LoadEffect(t.Context(), invocation.ID)
	if err != nil || effect.RunID != invocation.RunID || effect.Phase != kernel.EffectPending || len(effect.Outcome) != 0 {
		t.Fatalf("unknown Model outcome gained durable evidence: %+v %v", effect, err)
	}
}
