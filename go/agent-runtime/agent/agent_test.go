package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	interactionadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/adapters/interaction"
	runfeedadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/adapters/runfeed"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	runtimemodel "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runfeed"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

const (
	publishToolKey         = "story.publish_change_set"
	publishToolName        = "story_publish_change_set"
	manifestToolKey        = "story.get_manifest"
	manifestToolName       = "story_get_manifest"
	selectionToolKey       = "story.get_selection"
	selectionToolName      = "story_get_selection"
	committedDisposition   = "committed"
	defaultTenantID        = "default"
	conversationThreadKind = "conversation"
	callGood               = "call_good"
	callOne                = "call_1"
	callTwo                = "call_2"
	hostedImageToolKey     = "openai.image_generation"
)

var (
	errDomainRejected           = errors.New("domain rejected arguments")
	errDatabaseUnavailable      = errors.New("database unavailable")
	errUnexpectedCompletionTool = errors.New("completion repair must not call Tools")
)

type requiredApprovalPolicy struct{ name string }

func (policy requiredApprovalPolicy) Name() string { return policy.name }

func (policy requiredApprovalPolicy) Approval(
	context.Context,
	plugin.ToolInvocation,
) (plugin.ApprovalRequirement, error) {
	return plugin.ApprovalRequired, nil
}

func newTestRuntimeAndApprovals(t *testing.T) (*kernel.Runtime, *interaction.Approvals) {
	t.Helper()
	runtime, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	approvals, err := interaction.New(runtime)
	if err != nil {
		t.Fatal(err)
	}
	return runtime, approvals
}

type perRunLimitModel struct {
	calls int
}

type duplicateToolCallIDModel struct{}

func (duplicateToolCallIDModel) Generate(_ context.Context, _ runtimemodel.Request) (runtimemodel.Response, error) {
	return runtimemodel.Response{ToolCalls: []tools.Call{
		{ID: callOne, ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`)},
		{ID: callOne, ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`)},
	}}, nil
}

func TestRunnerRejectsDuplicateToolCallIDsBeforeExecution(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	executions := 0
	registry := mustRegistry(t, []tools.Registration{{
		Definition: tools.Definition{Key: manifestToolKey, Name: manifestToolName, InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
			executions++
			return tools.ExecutionResult{Content: json.RawMessage(`{"ok":true}`), Receipt: tools.Receipt{ExecutionID: "read", Disposition: committedDisposition}}, nil
		}),
	}})
	runner := mustRunner(t, runtime, approvals, duplicateToolCallIDModel{}, registry)
	snapshot, err := runner.StartRun(t.Context(), startRequest(
		"run_duplicate_tool_ids", "request_duplicate_tool_ids", "read twice", manifestToolKey,
	))
	if err == nil || snapshot.Run.Status != kernel.RunStatusFailed {
		t.Fatalf("duplicate Tool call IDs must fail the Agent run: run=%#v err=%v", snapshot.Run, err)
	}
	if executions != 0 {
		t.Fatalf("duplicate Tool call IDs executed %d Tool calls", executions)
	}
}

func (model *perRunLimitModel) Generate(_ context.Context, _ runtimemodel.Request) (runtimemodel.Response, error) {
	model.calls++
	if model.calls == 1 {
		return runtimemodel.Response{ToolCalls: []tools.Call{
			{ID: callOne, ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`)},
			{ID: callTwo, ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`)},
		}}, nil
	}
	return runtimemodel.Response{Content: "done"}, nil
}

func TestRunnerClampsPerRunLimitsToDeploymentCeilings(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	registry := mustRegistry(t, []tools.Registration{{
		Definition: tools.Definition{
			Key: manifestToolKey, Name: manifestToolName,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
		Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
			return tools.ExecutionResult{
				Content: json.RawMessage(`{"ok":true}`),
				Receipt: tools.Receipt{ExecutionID: "read", Disposition: committedDisposition},
			}, nil
		}),
	}})
	model := &perRunLimitModel{}
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: runtime, Model: model, Catalog: registry, Executor: registry,
		Approvals: interactionadapter.New(approvals),
		Limits:    agent.Limits{MaxLLMCalls: 1, MaxToolCalls: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := startRequest("run_per_limits", "request_per_limits", "read twice", manifestToolKey)
	request.Limits = agent.Limits{MaxLLMCalls: 2, MaxToolCalls: 2}
	snapshot, err := runner.StartRun(t.Context(), request)
	if !errors.Is(err, agent.ErrCallLimit) {
		t.Fatalf("expected deployment Tool ceiling, got snapshot=%#v err=%v", snapshot.Run, err)
	}
	if snapshot.Run.Status != kernel.RunStatusFailed || snapshot.Run.ErrorCode != "agent.tool_limit" || model.calls != 1 {
		t.Fatalf("snapshot = %#v, model calls = %d", snapshot.Run, model.calls)
	}
	if !strings.Contains(string(snapshot.State), `"limits":{"maxLLMCalls":1,"maxToolCalls":1}`) {
		t.Fatalf("deployment ceilings were not frozen in state: %s", snapshot.State)
	}
}

func mustRegistry(t *testing.T, registrations []tools.Registration) *tools.Registry {
	t.Helper()
	registry, err := tools.NewRegistry(registrations)
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func mustRunner(
	t *testing.T,
	runtime *kernel.Runtime,
	approvals *interaction.Approvals,
	model runtimemodel.Client,
	registry *tools.Registry,
) *agent.Runner {
	t.Helper()
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: runtime, Model: model, Catalog: registry, Executor: registry,
		Approvals: interactionadapter.New(approvals),
	})
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

func startRequest(id, requestID, goal string, toolKeys ...string) agent.StartRequest {
	return agent.StartRequest{
		MaxModelOutputTokens: 128,
		ID:                   id, Actor: kernel.ActorRef{TenantID: defaultTenantID, ActorID: "1"},
		Thread:    kernel.ThreadRef{Kind: conversationThreadKind, ID: "conversation_1"},
		RequestID: requestID, Goal: goal, ToolKeys: toolKeys,
	}
}

type transcriptModel struct {
	t        *testing.T
	requests []runtimemodel.Request
}

type terminalToolModel struct {
	t     *testing.T
	calls int
}

type hostedCatalog struct {
	tool runtimemodel.HostedTool
}

func (catalog hostedCatalog) Resolve(_ context.Context, key string, _ string) (runtimemodel.HostedTool, bool, error) {
	if key != catalog.tool.Key {
		return runtimemodel.HostedTool{}, false, nil
	}
	return catalog.tool, true, nil
}

type hostedArtifactModel struct {
	t       *testing.T
	request runtimemodel.Request
}

func (model *hostedArtifactModel) Generate(_ context.Context, request runtimemodel.Request) (runtimemodel.Response, error) {
	model.request = request
	if len(request.Tools) != 0 {
		model.t.Fatalf("hosted Tool leaked into local definitions: %#v", request.Tools)
	}
	if len(request.HostedTools) != 1 || request.HostedTools[0].Key != hostedImageToolKey {
		model.t.Fatalf("hosted Tool activation missing: %#v", request.HostedTools)
	}
	return runtimemodel.Response{
		HostedToolCalls: []runtimemodel.HostedToolCall{{
			ID: "image_call_1", ToolKey: hostedImageToolKey, Status: "completed",
			Input: json.RawMessage(`{"prompt":"cat"}`),
		}},
		Artifacts: []runtimemodel.ArtifactRef{{
			ID: "file_image_1", Kind: "image", MediaType: "image/png", Name: "generated.png", SizeBytes: 128,
		}},
		Citations: []string{"artifact:file_image_1"},
	}, nil
}

func TestRunnerCompletesHostedToolArtifactWithoutPersistingBinary(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	registry := mustRegistry(t, nil)
	model := &hostedArtifactModel{t: t}
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: runtime, Model: model, Catalog: registry, Executor: registry,
		Approvals: interactionadapter.New(approvals),
		HostedTools: hostedCatalog{tool: runtimemodel.HostedTool{
			Key:    hostedImageToolKey,
			Target: json.RawMessage(`{"variants":[{"protocol":"openai_responses","payload":{"type":"image_generation"}}]}`),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := startRequest("run_hosted_image", "request_hosted_image", "draw a cat", hostedImageToolKey)
	request.ModelOptions = json.RawMessage(`{"reasoning":{"effort":"high"}}`)
	snapshot, err := runner.StartRun(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if string(model.request.ModelOptions) != string(request.ModelOptions) {
		t.Fatalf("model options = %s, want %s", model.request.ModelOptions, request.ModelOptions)
	}
	view, err := agent.ViewState(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if string(view.ModelOptions) != string(request.ModelOptions) {
		t.Fatalf("durable model options = %s, want %s", view.ModelOptions, request.ModelOptions)
	}
	assertHostedArtifactResult(t, snapshot)
}

func assertHostedArtifactResult(t *testing.T, snapshot kernel.Snapshot) {
	t.Helper()
	if snapshot.Run.Status != kernel.RunStatusCompleted || snapshot.Result == nil {
		t.Fatalf("unexpected snapshot: %#v", snapshot)
	}
	if snapshot.Result.ContentType != "agent_result" {
		t.Fatalf("content type = %q", snapshot.Result.ContentType)
	}
	var result agent.Result
	if err := json.Unmarshal(snapshot.Result.Content, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.HostedToolCalls) != 1 || len(result.Artifacts) != 1 || result.Artifacts[0].ID != "file_image_1" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if strings.Contains(string(snapshot.State), "iVBOR") || strings.Contains(string(snapshot.Result.Content), "iVBOR") {
		t.Fatalf("binary payload leaked into durable runtime data")
	}
}

func (model *terminalToolModel) Generate(
	_ context.Context,
	_ runtimemodel.Request,
) (runtimemodel.Response, error) {
	model.calls++
	if model.calls > 1 {
		model.t.Fatalf("terminal Tool triggered an extra model call")
	}
	return runtimemodel.Response{ToolCalls: []tools.Call{{
		ID: "call_publish", ToolKey: publishToolKey,
		Arguments: json.RawMessage(`{"title":"ready"}`),
	}}}, nil
}

func TestRunnerCompletesImmediatelyAfterTerminalTool(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	feed := newAgentTestFeed(t)
	executions := 0
	registry := mustRegistry(t, []tools.Registration{{
		Definition: tools.Definition{
			Key: publishToolKey, Name: publishToolName,
			InputSchema: json.RawMessage(`{"type":"object"}`),
			Terminal:    true,
		},
		Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
			executions++
			return tools.ExecutionResult{
				Content: json.RawMessage(`{"changeSetID":"change_1"}`),
				Receipt: tools.Receipt{ExecutionID: "call_publish", Disposition: committedDisposition},
			}, nil
		}),
	}})
	model := &terminalToolModel{t: t}
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: runtime, Model: model, Catalog: registry, Executor: registry,
		Approvals: interactionadapter.New(approvals), Observers: []plugin.Observer{runfeedadapter.New(feed)},
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := runner.StartRun(t.Context(), startRequest(
		"run_terminal", "request_terminal", "publish", publishToolKey,
	))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Run.Status != kernel.RunStatusCompleted || model.calls != 1 || executions != 1 || snapshot.Result == nil {
		t.Fatalf("snapshot = %#v, model calls = %d, executions = %d", snapshot.Run, model.calls, executions)
	}
	if snapshot.Result.ContentType != "application/json" || string(snapshot.Result.Content) != `{"changeSetID":"change_1"}` {
		t.Fatalf("terminal result = %#v", snapshot.Result)
	}
	assertAgentFeedTypes(t, feed, "run_terminal", []string{
		runfeed.EventRunStarted,
		runfeed.EventModelStarted,
		runfeed.EventModelCompleted,
		runfeed.EventToolRequested,
		runfeed.EventToolStarted,
		runfeed.EventToolCompleted,
		runfeed.EventRunCompleted,
	})
}

type approvalModel struct {
	calls int
}

func (model *approvalModel) Generate(context.Context, runtimemodel.Request) (runtimemodel.Response, error) {
	model.calls++
	if model.calls == 1 {
		return runtimemodel.Response{ToolCalls: []tools.Call{{
			ID: "approval_call", ToolKey: publishToolKey, Arguments: json.RawMessage(`{"title":"ready"}`),
		}}}, nil
	}
	return runtimemodel.Response{Content: "approved"}, nil
}

func TestToolApprovalUsesSameResumptionPolicyWithEitherLease(t *testing.T) {
	t.Parallel()
	for name, lease := range map[string]*agent.RunExecution{
		"default": nil,
		"tuned":   {OwnerID: "approval-worker", LeaseDuration: 5 * time.Minute},
	} {
		t.Run(name+"/deferred", func(t *testing.T) {
			fixture := newDeferredApprovalFixture(t, lease, true)
			waiting := startDeferredApproval(t, fixture)
			resolved := resolveDeferredApproval(t, fixture, waiting)
			completed, err := fixture.runner.Resume(t.Context(), resolved.Run.ID, resolved.Run.Revision)
			assertDeferredApprovalCompleted(t, fixture, completed, err)
		})
		t.Run(name+"/synchronous", func(t *testing.T) {
			fixture := newDeferredApprovalFixture(t, lease, false)
			waiting := startDeferredApproval(t, fixture)
			completed, err := fixture.runner.ResolveApproval(t.Context(), waiting.Run.ID, waiting.Run.Revision,
				plugin.ApprovalResponse{Decision: plugin.ApprovalApprove})
			assertDeferredApprovalCompleted(t, fixture, completed, err)
		})
	}
}

type deferredApprovalFixture struct {
	runner     *agent.Runner
	model      *approvalModel
	executions *int
}

func newDeferredApprovalFixture(t *testing.T, lease *agent.RunExecution, deferResumption bool) deferredApprovalFixture {
	t.Helper()
	runtime, approvals := newTestRuntimeAndApprovals(t)
	executions := 0
	registry := mustRegistry(t, []tools.Registration{{
		Definition: tools.Definition{
			Key: publishToolKey, Name: publishToolName,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
		Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
			executions++
			return tools.ExecutionResult{
				Content: json.RawMessage(`{"ok":true}`),
				Receipt: tools.Receipt{ExecutionID: "approval_call", Disposition: committedDisposition},
			}, nil
		}),
	}})
	model := &approvalModel{}
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: runtime, Model: model, Catalog: registry, Executor: registry,
		Approvals:        interactionadapter.New(approvals),
		ApprovalPolicies: []plugin.ApprovalPolicy{requiredApprovalPolicy{name: "test-required"}},
		RunExecution:     lease,
		DeferResumption:  deferResumption,
	})
	if err != nil {
		t.Fatal(err)
	}
	return deferredApprovalFixture{runner: runner, model: model, executions: &executions}
}

func startDeferredApproval(t *testing.T, fixture deferredApprovalFixture) kernel.Snapshot {
	t.Helper()
	waiting, err := fixture.runner.StartRun(t.Context(), startRequest(
		"run_deferred_approval", "request_deferred_approval", "publish", publishToolKey,
	))
	if err != nil || waiting.Run.Status != kernel.RunStatusWaitingInput || *fixture.executions != 0 {
		t.Fatalf("waiting=%#v executions=%d err=%v", waiting.Run, *fixture.executions, err)
	}
	return waiting
}

func resolveDeferredApproval(
	t *testing.T,
	fixture deferredApprovalFixture,
	waiting kernel.Snapshot,
) kernel.Snapshot {
	t.Helper()
	resolved, err := fixture.runner.ResolveApproval(t.Context(), waiting.Run.ID, waiting.Run.Revision,
		plugin.ApprovalResponse{Decision: plugin.ApprovalApprove})
	if err != nil || resolved.Run.Status != kernel.RunStatusRunning || *fixture.executions != 0 {
		t.Fatalf("resolved=%#v executions=%d err=%v", resolved.Run, *fixture.executions, err)
	}
	return resolved
}

func assertDeferredApprovalCompleted(
	t *testing.T,
	fixture deferredApprovalFixture,
	completed kernel.Snapshot,
	err error,
) {
	t.Helper()
	if err != nil || completed.Run.Status != kernel.RunStatusCompleted ||
		*fixture.executions != 1 || fixture.model.calls != 2 {
		t.Fatalf(
			"completed=%#v executions=%d calls=%d err=%v",
			completed.Run, *fixture.executions, fixture.model.calls, err,
		)
	}
}

type deltaThenFailureModel struct {
	streamCalls int
	unaryCalls  int
}

func (model *deltaThenFailureModel) Generate(context.Context, runtimemodel.Request) (runtimemodel.Response, error) {
	model.unaryCalls++
	return runtimemodel.Response{Content: "unexpected"}, nil
}

func (model *deltaThenFailureModel) GenerateStream(
	_ context.Context,
	_ runtimemodel.Request,
	onEvent func(runtimemodel.StreamEvent) error,
) (runtimemodel.Response, error) {
	model.streamCalls++
	if err := onEvent(runtimemodel.StreamEvent{Delta: "partial"}); err != nil {
		return runtimemodel.Response{}, err
	}
	return runtimemodel.Response{}, errDatabaseUnavailable
}

func TestRunnerDoesNotReplayModelAfterStreamDeltaFailure(t *testing.T) {
	t.Parallel()
	runtime, approvals := newTestRuntimeAndApprovals(t)
	feed := newAgentTestFeed(t)
	registry := mustRegistry(t, nil)
	model := &deltaThenFailureModel{}
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: runtime, Model: model, Catalog: registry, Executor: registry,
		Approvals: interactionadapter.New(approvals), Observers: []plugin.Observer{runfeedadapter.New(feed)},
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := runner.StartRun(t.Context(), startRequest("run_stream_failure", "request_stream_failure", "answer"))
	assertStreamFailureRun(t, snapshot, err, model)
	assertStreamFailureFeed(t, feed, snapshot.Run.ID)
	view := mustModelInvocationView(t, snapshot)
	if len(view.ModelInvocations) != 1 || view.ModelInvocations[0].DispatchAttempt != 1 || view.ModelInvocations[0].CompletedAt != nil || view.Budget.Usage.LLMCalls != 0 || view.Budget.Usage.ToolCalls != 0 {
		t.Fatalf("partial stream fabricated a receipt or billing: %+v", view)
	}
	before := mustLoadModelInvocationRun(t, runtime, snapshot.Run.ID)
	_, resumeErr := runner.Resume(t.Context(), before.Run.ID, before.Run.Revision)
	after := mustLoadModelInvocationRun(t, runtime, before.Run.ID)
	if !errors.Is(resumeErr, agent.ErrModelOutcomeUnknown) || model.streamCalls != 1 || model.unaryCalls != 0 || !reflect.DeepEqual(before, after) {
		t.Fatalf("partial stream replayed or changed: %v", resumeErr)
	}
}

func assertStreamFailureRun(
	t *testing.T,
	snapshot kernel.Snapshot,
	err error,
	model *deltaThenFailureModel,
) {
	t.Helper()
	if !errors.Is(err, agent.ErrModelFailure) || !errors.Is(err, agent.ErrModelOutcomeUnknown) || !errors.Is(err, errDatabaseUnavailable) || snapshot.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("snapshot = %#v, error = %v", snapshot.Run, err)
	}
	if model.streamCalls != 1 || model.unaryCalls != 0 {
		t.Fatalf("model calls = stream %d, unary %d", model.streamCalls, model.unaryCalls)
	}
}

func assertStreamFailureFeed(t *testing.T, feed *runfeed.Feed, runID string) {
	t.Helper()
	events, replayErr := feed.Replay(t.Context(), runID, 0)
	if replayErr != nil {
		t.Fatal(replayErr)
	}
	assertAgentFeedTypes(t, feed, runID, []string{
		runfeed.EventRunStarted,
		runfeed.EventModelStarted,
		runfeed.EventModelDelta,
	})
	var streamEvent runtimemodel.StreamEvent
	if len(events) != 3 || json.Unmarshal(events[2].Data, &streamEvent) != nil || streamEvent.Delta != "partial" || events[2].Terminal {
		t.Fatalf("stream failure events = %#v", events)
	}
}

func newAgentTestFeed(t *testing.T) *runfeed.Feed {
	t.Helper()
	feed, err := runfeed.New(memory.NewRunFeedStore(), runfeed.Options{
		Retention: time.Minute, PollInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return feed
}

func assertAgentFeedTypes(t *testing.T, feed *runfeed.Feed, runID string, want []string) {
	t.Helper()
	events, err := feed.Replay(t.Context(), runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(events))
	for _, event := range events {
		got = append(got, event.Type)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("feed types = %#v, want %#v", got, want)
	}
}

type invalidTerminalBatchModel struct{}

func (invalidTerminalBatchModel) Generate(_ context.Context, _ runtimemodel.Request) (runtimemodel.Response, error) {
	return runtimemodel.Response{ToolCalls: []tools.Call{
		{ID: "call_publish", ToolKey: publishToolKey, Arguments: json.RawMessage(`{}`)},
		{ID: "call_read", ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`)},
	}}, nil
}

func TestRunnerRejectsTerminalToolBeforeBatchEnd(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	executions := 0
	handler := tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
		executions++
		return tools.ExecutionResult{
			Content: json.RawMessage(`{}`),
			Receipt: tools.Receipt{ExecutionID: "receipt", Disposition: committedDisposition},
		}, nil
	})
	registry := mustRegistry(t, []tools.Registration{
		{
			Definition: tools.Definition{
				Key: publishToolKey, Name: publishToolName,
				InputSchema: json.RawMessage(`{"type":"object"}`),
				Terminal:    true,
			},
			Handler: handler,
		},
		{
			Definition: tools.Definition{
				Key: manifestToolKey, Name: manifestToolName,
				InputSchema: json.RawMessage(`{"type":"object"}`),
			},
			Handler: handler,
		},
	})
	runner := mustRunner(t, runtime, approvals, invalidTerminalBatchModel{}, registry)
	snapshot, err := runner.StartRun(t.Context(), startRequest(
		"run_invalid_terminal_batch", "request_invalid_terminal_batch", "publish then read",
		publishToolKey, manifestToolKey,
	))
	if !errors.Is(err, tools.ErrInvalidCall) || snapshot.Run.Status != kernel.RunStatusFailed || executions != 0 {
		t.Fatalf("snapshot = %#v, error = %v, executions = %d", snapshot.Run, err, executions)
	}
}

type fatalToolModel struct{}

func (fatalToolModel) Generate(_ context.Context, _ runtimemodel.Request) (runtimemodel.Response, error) {
	return runtimemodel.Response{ToolCalls: []tools.Call{{
		ID: "call_fatal", ToolKey: publishToolKey, Arguments: json.RawMessage(`{}`),
	}}}, nil
}

func TestRunnerStillFailsUnmarkedToolErrors(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	registry := mustRegistry(t, []tools.Registration{{
		Definition: tools.Definition{
			Key: publishToolKey, Name: publishToolName,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
		Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
			return tools.ExecutionResult{}, errDatabaseUnavailable
		}),
	}})
	runner := mustRunner(t, runtime, approvals, fatalToolModel{}, registry)
	snapshot, err := runner.StartRun(t.Context(), startRequest(
		"run_fatal", "request_fatal", "publish a change set", publishToolKey,
	))
	if !errors.Is(err, agent.ErrToolOutcomeUnknown) || snapshot.Run.Status != kernel.RunStatusRunning || snapshot.Run.ErrorCode != "" {
		t.Fatalf("snapshot = %#v, error = %v", snapshot.Run, err)
	}
}

func (model *transcriptModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	model.requests = append(model.requests, request)
	switch len(model.requests) {
	case 1:
		return transcriptInitialResponse(model.t, request)
	case 2:
		return transcriptCompletionResponse(model.t, request)
	default:
		model.t.Fatalf("unexpected model call %d", len(model.requests))
		return runtimemodel.Response{}, nil
	}
}

func transcriptInitialResponse(t *testing.T, request runtimemodel.Request) (runtimemodel.Response, error) {
	t.Helper()
	if len(request.Messages) != 1 || request.Messages[0].Role != runtimemodel.RoleUser {
		t.Fatalf("first transcript = %#v", request.Messages)
	}
	return runtimemodel.Response{
		Content: "I will inspect the frozen manifest and current units first.",
		ToolCalls: []tools.Call{
			{ID: callOne, ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`)},
			{ID: callTwo, ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`)},
		},
	}, nil
}

func transcriptCompletionResponse(t *testing.T, request runtimemodel.Request) (runtimemodel.Response, error) {
	t.Helper()
	if len(request.Messages) != 4 {
		t.Fatalf("second transcript length = %d, want 4", len(request.Messages))
	}
	assertAssistantToolBatch(t, request.Messages[1])
	assertOrderedToolResults(t, request.Messages[2:])
	return runtimemodel.Response{Content: "completed"}, nil
}

func assertAssistantToolBatch(t *testing.T, assistant runtimemodel.Message) {
	t.Helper()
	if assistant.Role != runtimemodel.RoleAssistant ||
		runtimemodel.TextValue(assistant.Content) != "I will inspect the frozen manifest and current units first." ||
		len(assistant.ToolCalls) != 2 ||
		assistant.ToolCalls[0].ID != callOne || assistant.ToolCalls[0].ToolKey != manifestToolKey ||
		assistant.ToolCalls[1].ID != callTwo || assistant.ToolCalls[1].ToolKey != manifestToolKey {
		t.Fatalf("assistant tool turn = %#v", assistant)
	}
}

func assertOrderedToolResults(t *testing.T, messages []runtimemodel.Message) {
	t.Helper()
	for index, callID := range []string{callOne, callTwo} {
		toolResult := messages[index]
		if toolResult.Role != runtimemodel.RoleTool || toolResult.ToolCallID != callID ||
			runtimemodel.TextValue(toolResult.Content) != `{"storyID":"story_1"}` {
			t.Fatalf("tool result turn %d = %#v", index, toolResult)
		}
	}
}

func TestRunnerPreservesAssistantToolCallBatchBeforeOrderedResults(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	registry := mustRegistry(t, []tools.Registration{{
		Definition: tools.Definition{
			Key: manifestToolKey, Name: manifestToolName,
			InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`),
		},
		Handler: tools.HandlerFunc(func(
			_ context.Context,
			request tools.ExecutionRequest,
		) (tools.ExecutionResult, error) {
			if request.Call.ID != callOne && request.Call.ID != callTwo {
				t.Fatalf("tool call ID = %q", request.Call.ID)
			}
			return tools.ExecutionResult{
				Content: json.RawMessage(`{"storyID":"story_1"}`),
				Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: committedDisposition},
			}, nil
		}),
	}})
	model := &transcriptModel{t: t}
	runner := mustRunner(t, runtime, approvals, model, registry)
	snapshot, err := runner.StartRun(t.Context(), startRequest(
		"run_1", "request_1", "read the manifest", manifestToolKey,
	))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Run.Status != kernel.RunStatusCompleted || len(model.requests) != 2 {
		t.Fatalf("run = %#v, model calls = %d", snapshot.Run, len(model.requests))
	}
	view, err := agent.ViewState(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Messages) != 5 || view.Budget.Usage.LLMCalls != 2 || view.Budget.Usage.ToolCalls != 2 {
		t.Fatalf("view = %#v", view)
	}
	if view.Messages[1].ToolCalls[0].ID != callOne || view.Messages[2].ToolCallID != callOne {
		t.Fatalf("view transcript = %#v", view.Messages)
	}
	view.Messages[1].ToolCalls[0].ID = "mutated"
	view.ToolKeys[0] = "mutated"
	reloaded, err := agent.ViewState(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Messages[1].ToolCalls[0].ID != callOne || reloaded.ToolKeys[0] != manifestToolKey {
		t.Fatalf("view mutated persisted state = %#v", reloaded)
	}
}
