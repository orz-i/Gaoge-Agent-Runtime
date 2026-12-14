package agent_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	interactionadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/adapters/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	runtimemodel "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func TestRunnerLetsModelCorrectToolSchemaViolationBeforeHandler(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	executions := 0
	registry := mustRegistry(t, []tools.Registration{{
		Definition: tools.Definition{
			Key: publishToolKey, Name: publishToolName,
			InputSchema: json.RawMessage(`{
				"type":"object","additionalProperties":false,"required":["title"],
				"properties":{"title":{"type":"string","minLength":1}}
			}`),
		},
		Handler: tools.HandlerFunc(func(
			_ context.Context,
			request tools.ExecutionRequest,
		) (tools.ExecutionResult, error) {
			executions++
			if request.Call.ID != callGood || string(request.Call.Arguments) != `{"title":"fixed"}` {
				t.Fatalf("handler received unexpected call: %#v", request.Call)
			}
			return tools.ExecutionResult{
				Content: json.RawMessage(`{"changeSetID":"change_1"}`),
				Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: committedDisposition},
			}, nil
		}),
	}})
	model := &schemaCorrectionModel{t: t}
	runner := mustRunner(t, runtime, approvals, model, registry)
	completed, err := runner.StartRun(t.Context(), startRequest(
		"run_schema_correction", "request_schema_correction", "publish a change set", publishToolKey,
	))
	if err != nil {
		t.Fatal(err)
	}
	if completed.Run.Status != kernel.RunStatusCompleted || model.calls != 3 || executions != 1 {
		t.Fatalf("run=%#v modelCalls=%d handlerExecutions=%d", completed.Run, model.calls, executions)
	}
}

type schemaCorrectionModel struct {
	t     *testing.T
	calls int
}

func (model *schemaCorrectionModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	model.calls++
	switch model.calls {
	case 1:
		return runtimemodel.Response{ToolCalls: []tools.Call{{
			ID: "call_schema_bad", ToolKey: publishToolKey, Arguments: json.RawMessage(`{"unexpected":true}`),
		}}}, nil
	case 2:
		if len(request.Messages) < 3 {
			model.t.Fatalf("schema correction transcript = %#v", request.Messages)
		}
		last := request.Messages[len(request.Messages)-1]
		var payload struct {
			Retryable bool `json:"retryable"`
			Error     struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if last.Role != runtimemodel.RoleTool || last.ToolCallID != "call_schema_bad" ||
			json.Unmarshal([]byte(runtimemodel.TextValue(last.Content)), &payload) != nil || !payload.Retryable || payload.Error.Code != "tool.arguments_schema" {
			model.t.Fatalf("schema correction payload = %#v content=%q", last, runtimemodel.TextValue(last.Content))
		}
		return runtimemodel.Response{ToolCalls: []tools.Call{{
			ID: callGood, ToolKey: publishToolKey, Arguments: json.RawMessage(`{"title":"fixed"}`),
		}}}, nil
	case 3:
		return runtimemodel.Response{Content: "completed after schema correction"}, nil
	default:
		model.t.Fatalf("unexpected schema correction call %d", model.calls)
		return runtimemodel.Response{}, nil
	}
}

type requiredPublisherModel struct {
	t     *testing.T
	calls int
}

func (model *requiredPublisherModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	model.calls++
	switch model.calls {
	case 1:
		if request.RequireToolCall {
			model.t.Fatal("required Tool choice activated before completion correction")
		}
		return runtimemodel.Response{Content: "the publisher is unavailable"}, nil
	case 2:
		guidanceFound := false
		for _, message := range request.Messages {
			if message.Role == runtimemodel.RoleSystem && strings.Contains(runtimemodel.TextValue(message.Content), "Completion rejected") {
				guidanceFound = true
			}
		}
		if !guidanceFound {
			model.t.Fatalf("required Tool completion guidance missing: %#v", request.Messages)
		}
		if len(request.Tools) != 1 || request.Tools[0].Key != publishToolKey {
			model.t.Fatalf("completion correction did not isolate required Tool: %#v", request.Tools)
		}
		if !request.RequireToolCall {
			model.t.Fatal("required Tool choice missing after completion correction")
		}
		return runtimemodel.Response{ToolCalls: []tools.Call{{
			ID: callGood, ToolKey: publishToolKey, Arguments: json.RawMessage(`{"title":"draft"}`),
		}}}, nil
	default:
		return runtimemodel.Response{Content: "published"}, nil
	}
}

func TestRunnerRejectsCompletionUntilRequiredToolSucceeds(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	registry := mustRegistry(t, []tools.Registration{
		{
			Definition: tools.Definition{
				Key: publishToolKey, Name: publishToolName,
				InputSchema: json.RawMessage(`{"type":"object"}`),
			},
			Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
				return tools.ExecutionResult{
					Content: json.RawMessage(`{"changeSetID":"change_set_1"}`),
					Receipt: tools.Receipt{ExecutionID: callGood, Disposition: committedDisposition},
				}, nil
			}),
		},
		{
			Definition: tools.Definition{
				Key: selectionToolKey, Name: selectionToolName,
				InputSchema: json.RawMessage(`{"type":"object"}`),
			},
			Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
				return tools.ExecutionResult{
					Content: json.RawMessage(`{"selection":"foundation"}`),
					Receipt: tools.Receipt{ExecutionID: callGood, Disposition: committedDisposition},
				}, nil
			}),
		},
	})
	model := &requiredPublisherModel{t: t}
	runner := mustRunner(t, runtime, approvals, model, registry)
	request := startRequest(
		"run_required_publisher",
		"request_required_publisher",
		"publish",
		publishToolKey,
		selectionToolKey,
	)
	request.RequiredToolKeys = []string{publishToolKey}

	snapshot, err := runner.StartRun(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Run.Status != kernel.RunStatusCompleted || model.calls != 3 {
		t.Fatalf("snapshot = %#v, model calls = %d", snapshot.Run, model.calls)
	}
	view, err := agent.ViewState(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.RequiredToolKeys) != 1 || view.RequiredToolKeys[0] != publishToolKey {
		t.Fatalf("required Tool Keys = %#v", view.RequiredToolKeys)
	}
}

type correctingCompletionPolicy struct{}

func (correctingCompletionPolicy) ValidateCompletion(
	_ context.Context,
	_ kernel.Run,
	response runtimemodel.Response,
) (agent.CompletionCorrection, error) {
	if json.Valid([]byte(response.Content)) {
		return agent.CompletionCorrection{}, nil
	}
	return agent.CompletionCorrection{
		Code:            "test.invalid_json",
		Message:         "return valid JSON without trailing commas",
		BlockedToolKeys: []string{manifestToolKey},
	}, nil
}

type correctingCompletionModel struct {
	t     *testing.T
	calls int
}

func (model *correctingCompletionModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	model.calls++
	if model.calls == 1 {
		return runtimemodel.Response{Content: `{"ok":true,}`}, nil
	}
	if len(request.Tools) != 0 {
		model.t.Fatalf("blocked Tools remained available during completion repair: %#v", request.Tools)
	}
	var sawInvalid, sawGuidance bool
	for _, message := range request.Messages {
		if message.Role == runtimemodel.RoleAssistant && runtimemodel.TextValue(message.Content) == `{"ok":true,}` {
			sawInvalid = true
		}
		if message.Role == runtimemodel.RoleSystem && strings.Contains(runtimemodel.TextValue(message.Content), "return valid JSON without trailing commas") {
			sawGuidance = true
		}
	}
	if !sawInvalid || !sawGuidance {
		model.t.Fatalf("completion repair transcript = %#v", request.Messages)
	}
	return runtimemodel.Response{Content: `{"ok":true}`}, nil
}

func completionRepairRegistry(t *testing.T) *tools.Registry {
	t.Helper()
	return mustRegistry(t, []tools.Registration{{
		Definition: tools.Definition{
			Key: manifestToolKey, Name: manifestToolName,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
		Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
			return tools.ExecutionResult{}, errUnexpectedCompletionTool
		}),
	}})
}

func assertCorrectedCompletionSnapshot(
	t *testing.T,
	runtime *kernel.Runtime,
	snapshot kernel.Snapshot,
	modelCalls int,
) {
	t.Helper()
	if snapshot.Run.Status != kernel.RunStatusCompleted || modelCalls != 2 {
		t.Fatalf("snapshot = %#v, model calls = %d", snapshot.Run, modelCalls)
	}
	if snapshot.Result == nil || string(snapshot.Result.Content) != `"{\"ok\":true}"` {
		t.Fatalf("terminal result = %#v", snapshot.Result)
	}
	events, err := runtime.ListEvents(t.Context(), snapshot.Run.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Type == "agent.completion_corrected" && event.Message == "test.invalid_json" {
			return
		}
	}
	t.Fatalf("completion correction event missing: %#v", events)
}

func TestRunnerCorrectsRejectedTerminalCompletionInSameRun(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	registry := completionRepairRegistry(t)
	model := &correctingCompletionModel{t: t}
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: runtime, Model: model, Catalog: registry, Executor: registry,
		Approvals:          interactionadapter.New(approvals),
		CompletionPolicies: []agent.CompletionPolicy{correctingCompletionPolicy{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := runner.StartRun(t.Context(), startRequest(
		"run_completion_repair", "request_completion_repair", "return JSON", manifestToolKey,
	))
	if err != nil {
		t.Fatal(err)
	}
	assertCorrectedCompletionSnapshot(t, runtime, snapshot, model.calls)
}

type repeatedReadModel struct {
	t        *testing.T
	requests []runtimemodel.Request
}

func (model *repeatedReadModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	model.requests = append(model.requests, request)
	hasRepeatedTool := false
	for _, definition := range request.Tools {
		if definition.Key == manifestToolKey {
			hasRepeatedTool = true
			break
		}
	}
	if hasRepeatedTool {
		callIDs := [...]string{"repeat_1", "repeat_2", "repeat_3", "repeat_4", "repeat_5", "repeat_6", "repeat_7", "repeat_8"}
		return runtimemodel.Response{ToolCalls: []tools.Call{{
			ID: callIDs[len(model.requests)-1], ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`),
		}}}, nil
	}
	if len(model.requests) != 3 {
		model.t.Fatalf("tool suppressed after %d model requests", len(model.requests))
	}
	guarded := false
	for _, message := range request.Messages {
		if message.Role == runtimemodel.RoleSystem && strings.Contains(runtimemodel.TextValue(message.Content), "same successful results twice") {
			guarded = true
		}
	}
	if !guarded {
		model.t.Fatalf("repeated Tool guidance missing: %#v", request.Messages)
	}
	return runtimemodel.Response{Content: "continued without repeating the read"}, nil
}

type repeatedReadBatchModel struct {
	t        *testing.T
	requests []runtimemodel.Request
}

type alternatingRepeatedReadModel struct {
	t        *testing.T
	requests []runtimemodel.Request
}

func (model *alternatingRepeatedReadModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	model.requests = append(model.requests, request)
	available := make(map[string]bool, len(request.Tools))
	for _, definition := range request.Tools {
		available[definition.Key] = true
	}
	switch len(model.requests) {
	case 1:
		return runtimemodel.Response{ToolCalls: []tools.Call{
			{ID: "alternating_selection_1", ToolKey: selectionToolKey, Arguments: json.RawMessage(`{}`)},
			{ID: "alternating_manifest_1", ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`)},
		}}, nil
	case 2:
		return runtimemodel.Response{ToolCalls: []tools.Call{{
			ID: "alternating_selection_2", ToolKey: selectionToolKey, Arguments: json.RawMessage(`{}`),
		}}}, nil
	case 3:
		return model.alternatingManifestResponse(request, available), nil
	case 4:
		return model.alternatingCompletionResponse(request, available), nil
	default:
		model.t.Fatalf("unexpected model request count: %d", len(model.requests))
		return runtimemodel.Response{}, nil
	}
}

func (model *alternatingRepeatedReadModel) alternatingManifestResponse(
	request runtimemodel.Request,
	available map[string]bool,
) runtimemodel.Response {
	if available[selectionToolKey] || !available[manifestToolKey] {
		model.t.Fatalf("selection Tool was not isolated after repetition: %#v", request.Tools)
	}
	return runtimemodel.Response{ToolCalls: []tools.Call{{
		ID: "alternating_manifest_2", ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`),
	}}}
}

func (model *alternatingRepeatedReadModel) alternatingCompletionResponse(
	request runtimemodel.Request,
	available map[string]bool,
) runtimemodel.Response {
	if available[selectionToolKey] || available[manifestToolKey] {
		model.t.Fatalf("alternating repeated Tools remained available: %#v", request.Tools)
	}
	return runtimemodel.Response{Content: "continued after alternating reads"}
}

func (model *repeatedReadBatchModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	model.requests = append(model.requests, request)
	available := make(map[string]bool, len(request.Tools))
	for _, definition := range request.Tools {
		available[definition.Key] = true
	}
	if len(model.requests) == 1 {
		return runtimemodel.Response{ToolCalls: []tools.Call{
			{ID: "batch_selection_1", ToolKey: selectionToolKey, Arguments: json.RawMessage(`{}`)},
			{ID: "batch_manifest_1", ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`)},
		}}, nil
	}
	if available[selectionToolKey] {
		return runtimemodel.Response{ToolCalls: []tools.Call{{
			ID: "batch_selection_2", ToolKey: selectionToolKey, Arguments: json.RawMessage(`{}`),
		}}}, nil
	}
	if len(model.requests) != 3 || !available[manifestToolKey] {
		model.t.Fatalf("batch Tool suppression request = %#v", request)
	}
	return runtimemodel.Response{Content: "continued after the repeated batch subset"}, nil
}

func TestRunnerSuppressesRepeatedToolSubsetAcrossConsecutiveBatches(t *testing.T) {
	model := &repeatedReadBatchModel{t: t}
	runner, toolCalls := newRepeatedBatchRunner(t, model)
	snapshot, err := runner.StartRun(t.Context(), startRequest(
		"run_repeated_batch", "request_repeated_batch", "continue after reading",
		selectionToolKey, manifestToolKey,
	))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Run.Status != kernel.RunStatusCompleted || len(model.requests) != 3 || *toolCalls != 3 {
		t.Fatalf("run = %#v, model calls = %d, tool calls = %d", snapshot.Run, len(model.requests), *toolCalls)
	}
}

func TestRunnerSuppressesRepeatedToolKeysAcrossAlternatingBatches(t *testing.T) {
	model := &alternatingRepeatedReadModel{t: t}
	runner, toolCalls := newRepeatedBatchRunner(t, model)
	snapshot, err := runner.StartRun(t.Context(), startRequest(
		"run_alternating_repeated_batch", "request_alternating_repeated_batch", "continue after reading",
		selectionToolKey, manifestToolKey,
	))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Run.Status != kernel.RunStatusCompleted || len(model.requests) != 4 || *toolCalls != 4 {
		t.Fatalf("run = %#v, model calls = %d, tool calls = %d", snapshot.Run, len(model.requests), *toolCalls)
	}
}

func newRepeatedBatchRunner(t *testing.T, client runtimemodel.Client) (*agent.Runner, *int) {
	t.Helper()
	runtime, approvals := newTestRuntimeAndApprovals(t)
	toolCalls := 0
	readHandler := tools.HandlerFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
		toolCalls++
		return tools.ExecutionResult{
			Content: json.RawMessage(`{"storyID":"story_1"}`),
			Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: committedDisposition},
		}, nil
	})
	registry := mustRegistry(t, []tools.Registration{
		{Definition: tools.Definition{
			Key: selectionToolKey, Name: selectionToolName, InputSchema: json.RawMessage(`{"type":"object"}`),
		}, Handler: readHandler},
		{Definition: tools.Definition{
			Key: manifestToolKey, Name: manifestToolName, InputSchema: json.RawMessage(`{"type":"object"}`),
		}, Handler: readHandler},
	})
	return mustRunner(t, runtime, approvals, client, registry), &toolCalls
}

func TestRunnerSuppressesConsecutiveUnchangedToolLoopForOneModelStep(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	toolCalls := 0
	registry := mustRegistry(t, []tools.Registration{{
		Definition: tools.Definition{
			Key: manifestToolKey, Name: manifestToolName,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
		Handler: tools.HandlerFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
			toolCalls++
			return tools.ExecutionResult{
				Content: json.RawMessage(`{"storyID":"story_1"}`),
				Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: committedDisposition},
			}, nil
		}),
	}})
	model := &repeatedReadModel{t: t}
	runner := mustRunner(t, runtime, approvals, model, registry)
	snapshot, err := runner.StartRun(t.Context(), startRequest(
		"run_repeated_read", "request_repeated_read", "continue after reading", manifestToolKey,
	))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Run.Status != kernel.RunStatusCompleted || len(model.requests) != 3 || toolCalls != 2 {
		t.Fatalf("run = %#v, model calls = %d, tool calls = %d", snapshot.Run, len(model.requests), toolCalls)
	}
}

type correctionModel struct {
	t        *testing.T
	requests []runtimemodel.Request
}

func (model *correctionModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	model.requests = append(model.requests, request)
	switch len(model.requests) {
	case 1:
		return runtimemodel.Response{ToolCalls: []tools.Call{{
			ID: "call_bad", ToolKey: publishToolKey,
			Arguments: json.RawMessage(`{"unexpected":true}`),
		}}}, nil
	case 2:
		return correctionRetryResponse(model.t, request)
	case 3:
		return correctionCompletionResponse(model.t, request)
	default:
		model.t.Fatalf("unexpected correction model call %d", len(model.requests))
		return runtimemodel.Response{}, nil
	}
}

func correctionRetryResponse(t *testing.T, request runtimemodel.Request) (runtimemodel.Response, error) {
	t.Helper()
	if len(request.Messages) != 3 {
		t.Fatalf("correction transcript length = %d, want 3", len(request.Messages))
	}
	toolResult := request.Messages[2]
	if toolResult.Role != runtimemodel.RoleTool || toolResult.ToolCallID != "call_bad" {
		t.Fatalf("correction tool result = %#v", toolResult)
	}
	assertRecoverableCorrectionPayload(t, runtimemodel.TextValue(toolResult.Content))
	return runtimemodel.Response{ToolCalls: []tools.Call{{
		ID: callGood, ToolKey: publishToolKey,
		Arguments: json.RawMessage(`{"title":"fixed"}`),
	}}}, nil
}

func assertRecoverableCorrectionPayload(t *testing.T, content string) {
	t.Helper()
	var payload struct {
		OK        bool `json:"ok"`
		Retryable bool `json:"retryable"`
		Error     struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(content), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.OK || !payload.Retryable || payload.Error.Code != "story.invalid_arguments" || payload.Error.Message != "remove unexpected" {
		t.Fatalf("correction payload = %#v", payload)
	}
}

func correctionCompletionResponse(t *testing.T, request runtimemodel.Request) (runtimemodel.Response, error) {
	t.Helper()
	if len(request.Messages) != 5 || request.Messages[4].Role != runtimemodel.RoleTool || request.Messages[4].ToolCallID != callGood {
		t.Fatalf("corrected transcript = %#v", request.Messages)
	}
	return runtimemodel.Response{Content: "completed after correction"}, nil
}

func TestRunnerLetsModelCorrectExplicitRecoverableToolError(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	toolCalls := 0
	registry := mustRegistry(t, []tools.Registration{{
		Definition: tools.Definition{
			Key: publishToolKey, Name: publishToolName,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
		Handler: tools.HandlerFunc(func(
			_ context.Context,
			request tools.ExecutionRequest,
		) (tools.ExecutionResult, error) {
			toolCalls++
			if toolCalls == 1 {
				return tools.RecoverableNoEffectResult(request.Call.ID, tools.NewRecoverableCallError(
					"story.invalid_arguments",
					"remove unexpected",
					errDomainRejected,
				))
			}
			if request.Call.ID != callGood {
				t.Fatalf("corrected tool call ID = %q", request.Call.ID)
			}
			return tools.ExecutionResult{
				Content: json.RawMessage(`{"changeSetID":"change_1"}`),
				Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: committedDisposition},
			}, nil
		}),
	}})
	model := &correctionModel{t: t}
	runner := mustRunner(t, runtime, approvals, model, registry)
	snapshot, err := runner.StartRun(t.Context(), startRequest(
		"run_correction", "request_correction", "publish a change set", publishToolKey,
	))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Run.Status != kernel.RunStatusCompleted || len(model.requests) != 3 || toolCalls != 2 {
		t.Fatalf("run = %#v, model calls = %d, tool calls = %d", snapshot.Run, len(model.requests), toolCalls)
	}
}

type blockedCorrectionModel struct {
	t     *testing.T
	calls int
}

func (model *blockedCorrectionModel) Generate(
	_ context.Context,
	request runtimemodel.Request,
) (runtimemodel.Response, error) {
	model.calls++
	switch model.calls {
	case 1:
		assertModelToolAvailability(
			model.t,
			request,
			[]string{manifestToolKey, selectionToolKey, publishToolKey},
			nil,
		)
		return runtimemodel.Response{ToolCalls: []tools.Call{{
			ID: "call_read_budget", ToolKey: manifestToolKey, Arguments: json.RawMessage(`{}`),
		}}}, nil
	case 2:
		assertModelToolAvailability(
			model.t,
			request,
			[]string{publishToolKey},
			[]string{manifestToolKey, selectionToolKey},
		)
		if !request.RequireToolCall {
			model.t.Fatal("recoverable Tool correction did not require the next Tool call")
		}
		return runtimemodel.Response{ToolCalls: []tools.Call{{
			ID: callGood, ToolKey: publishToolKey, Arguments: json.RawMessage(`{"title":"ready"}`),
		}}}, nil
	default:
		model.t.Fatalf("unexpected blocked correction model call %d", model.calls)
		return runtimemodel.Response{}, nil
	}
}

func assertModelToolAvailability(
	t *testing.T,
	request runtimemodel.Request,
	want []string,
	blocked []string,
) {
	t.Helper()
	available := make(map[string]struct{}, len(request.Tools))
	for _, definition := range request.Tools {
		available[definition.Key] = struct{}{}
	}
	for _, key := range want {
		if _, ok := available[key]; !ok {
			t.Fatalf("model Tool %q unavailable in %#v", key, request.Tools)
		}
	}
	for _, key := range blocked {
		if _, ok := available[key]; ok {
			t.Fatalf("blocked model Tool %q still available in %#v", key, request.Tools)
		}
	}
}

func TestRunnerStopsOfferingToolsBlockedByRecoverableError(t *testing.T) {
	runtime, approvals := newTestRuntimeAndApprovals(t)
	readCalls := 0
	publishCalls := 0
	handler := tools.HandlerFunc(func(
		_ context.Context,
		request tools.ExecutionRequest,
	) (tools.ExecutionResult, error) {
		if request.Call.ToolKey != publishToolKey {
			readCalls++
			return tools.RecoverableNoEffectResult(request.Call.ID, tools.NewRecoverableCallErrorWithBlockedTools(
				"story.read_budget_exhausted",
				"publish now",
				errDomainRejected,
				manifestToolKey,
				selectionToolKey,
			))
		}
		publishCalls++
		return tools.ExecutionResult{
			Content: json.RawMessage(`{"changeSetID":"change_ready"}`),
			Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: committedDisposition},
		}, nil
	})
	registry := mustRegistry(t, []tools.Registration{
		{
			Definition: tools.Definition{
				Key: manifestToolKey, Name: manifestToolName,
				InputSchema: json.RawMessage(`{"type":"object"}`),
			},
			Handler: handler,
		},
		{
			Definition: tools.Definition{
				Key: selectionToolKey, Name: selectionToolName,
				InputSchema: json.RawMessage(`{"type":"object"}`),
			},
			Handler: handler,
		},
		{
			Definition: tools.Definition{
				Key: publishToolKey, Name: publishToolName,
				InputSchema: json.RawMessage(`{"type":"object"}`), Terminal: true,
			},
			Handler: handler,
		},
	})
	model := &blockedCorrectionModel{t: t}
	runner := mustRunner(t, runtime, approvals, model, registry)
	snapshot, err := runner.StartRun(t.Context(), startRequest(
		"run_blocked_correction",
		"request_blocked_correction",
		"publish after the read budget",
		manifestToolKey,
		selectionToolKey,
		publishToolKey,
	))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Run.Status != kernel.RunStatusCompleted || model.calls != 2 || readCalls != 1 || publishCalls != 1 {
		t.Fatalf(
			"run = %#v, model calls = %d, read calls = %d, publish calls = %d",
			snapshot.Run,
			model.calls,
			readCalls,
			publishCalls,
		)
	}
}
