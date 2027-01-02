package transport

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func phaseFixture(phase any, text string) map[string]any {
	return map[string]any{"type": "message", "id": "item-" + text, "role": "assistant", "status": "completed", "phase": phase, "content": []any{map[string]any{"type": "output_text", "text": text}}, "fixture_opaque": map[string]any{"keep": true}}
}
func TestResponsesPhaseProjection(t *testing.T) {
	commentary := phaseFixture("commentary", "Working")
	final := phaseFixture("final_answer", `{"ok":true}`)
	for _, adapter := range []string{AdapterOpenAIResponses, AdapterOpenRouterResponses} {
		t.Run(adapter, func(t *testing.T) {
			result, err := buildGenerateOutputFromParsedForAdapter(EndpointResponses, adapter, map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{commentary, final}, "output_text": "Working{\"ok\":true}"}, false)
			require.NoError(t, err)
			require.Equal(t, `{"ok":true}`, result.Text)
			require.False(t, result.Refused)
			if adapter == AdapterOpenAIResponses {
				require.Contains(t, result.ReplayStateJSON, `"phase":"commentary"`)
				require.Contains(t, result.ReplayStateJSON, "fixture_opaque")
			}
		})
	}
	refusal := phaseFixture("commentary", "")
	refusal["content"] = []any{map[string]any{"type": "refusal", "refusal": "Cannot comply."}}
	result, err := buildGenerateOutputFromParsedForAdapter(EndpointResponses, AdapterOpenAIResponses, map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{refusal, final}}, false)
	require.NoError(t, err)
	require.True(t, result.Refused)
	require.Equal(t, `{"ok":true}`, result.Text)
	for _, phase := range []any{nil, "legacy-absent"} {
		legacy := phaseFixture(phase, "Old answer")
		if phase == "legacy-absent" {
			delete(legacy, "phase")
		}
		result, err := buildGenerateOutputFromParsedForAdapter(EndpointResponses, AdapterOpenAIResponses, map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{legacy}}, false)
		require.NoError(t, err)
		require.Equal(t, "Old answer", result.Text)
	}
	call := map[string]any{"type": "function_call", "call_id": "c", "name": "lookup", "arguments": "{}"}
	for name, items := range map[string][]any{
		"unknown": {phaseFixture("future", "x")}, "empty": {phaseFixture("", "x")}, "nonstring": {phaseFixture(1, "x")},
		"commentary only": {commentary}, "late commentary": {final, commentary}, "duplicate final": {final, phaseFixture("final_answer", "other")},
		"mixed legacy": {phaseFixture(nil, "old"), final}, "final tool": {final, call}, "refusal tool": {refusal, call},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := buildGenerateOutputFromParsedForAdapter(EndpointResponses, AdapterOpenAIResponses, map[string]any{"id": "r", "object": "response", "status": "completed", "output": items}, false)
			require.ErrorIs(t, err, errInvalidResponsesPhase)
		})
	}
	result, err = buildGenerateOutputFromParsedForAdapter(EndpointResponses, AdapterOpenAIResponses, map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{commentary, call}}, false)
	require.NoError(t, err)
	require.Equal(t, "Working", result.Text)
	require.Len(t, result.ToolCalls, 1)
}
func TestResponsesPhaseStreaming(t *testing.T) {
	result := &GenerateOutput{}
	var visible strings.Builder
	callback := func(event GenerateStreamEvent) error { visible.WriteString(event.Delta); return nil }
	send := func(kind string, event map[string]any) {
		t.Helper()
		require.NoError(t, applyResponsesStreamEvent(AdapterOpenAIResponses, kind, event, "", result, callback))
	}
	commentary := phaseFixture("commentary", "Working")
	final := phaseFixture("final_answer", "answer")
	send("response.output_item.added", map[string]any{"output_index": 0, "item": commentary})
	send("response.output_text.delta", map[string]any{"output_index": 0, "item_id": commentary["id"], "delta": "Working"})
	send("response.output_text.done", map[string]any{"output_index": 0, "text": "Working"})
	send("response.output_item.added", map[string]any{"output_index": 1, "item": final})
	send("response.output_text.delta", map[string]any{"output_index": 1, "delta": "answer"})
	send("response.completed", map[string]any{"response": map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{commentary, final}}})
	require.Equal(t, "answer", result.Text)
	require.Equal(t, "answer", visible.String())
	require.Contains(t, result.ReplayStateJSON, "commentary")
	require.ErrorIs(t, applyResponsesStreamEvent(AdapterOpenAIResponses, "response.output_item.added", map[string]any{"output_index": 2, "item": phaseFixture("unknown", "bad")}, "", result, nil), errInvalidResponsesPhase)
	require.ErrorIs(t, applyResponsesStreamEvent(AdapterOpenAIResponses, "response.completed", map[string]any{"response": map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{commentary}}}, "", result, nil), errInvalidResponsesPhase)
}
func TestAnthropicMalformedStreamJSONFailsClosed(t *testing.T) {
	parser := &anthropicSSEParser{result: &GenerateOutput{}}
	require.Error(t, parser.dispatch(`{"type":"content_block_delta","index":`))
}

func TestResponsesUnassociatedStreamDeltasWaitForProjection(t *testing.T) {
	result := &GenerateOutput{}
	var visible strings.Builder
	callback := func(event GenerateStreamEvent) error { visible.WriteString(event.Delta); return nil }
	require.NoError(t, applyResponsesStreamEvent(AdapterOpenAIResponses, "response.output_text.delta", map[string]any{"item_id": "unseen", "output_index": 0, "delta": "Working"}, "", result, callback))
	require.Empty(t, visible.String())
	require.Empty(t, result.Text)
	require.NoError(t, rememberResponsesPhase(result, phaseFixture(nil, "legacy"), 0))
	require.NoError(t, applyResponsesTextDeltaEvent(map[string]any{"item_id": "other", "output_index": 0, "delta": "Working"}, result, callback))
	require.Empty(t, visible.String())
	final := phaseFixture("final_answer", "answer")
	require.NoError(t, applyResponsesCompletedEvent(AdapterOpenAIResponses, "response.completed", map[string]any{"response": map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{phaseFixture("commentary", "Working"), final}}}, result, callback))
	require.Equal(t, "answer", visible.String())
	require.Equal(t, "answer", result.Text)
}

func TestResponsesCompletedEmitsMissingTextExactlyOnce(t *testing.T) {
	for _, partial := range []string{"", "ans"} {
		t.Run(partial, func(t *testing.T) {
			result := &GenerateOutput{}
			var visible strings.Builder
			callback := func(event GenerateStreamEvent) error { visible.WriteString(event.Delta); return nil }
			final := phaseFixture("final_answer", "answer")
			require.NoError(t, rememberResponsesPhase(result, final, 0))
			if partial != "" {
				require.NoError(t, applyResponsesTextDeltaEvent(map[string]any{"output_index": 0, "delta": partial}, result, callback))
			}
			require.NoError(t, applyResponsesTextDoneEvent(map[string]any{"output_index": 0, "text": "answer"}, result, "text"))
			event := map[string]any{"response": map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{final}}}
			require.NoError(t, applyResponsesCompletedEvent(AdapterOpenAIResponses, "response.completed", event, result, callback))
			require.NoError(t, applyResponsesCompletedEvent(AdapterOpenAIResponses, "response.completed", event, result, callback))
			require.Equal(t, "answer", visible.String())
			require.Equal(t, "answer", result.Text)
		})
	}
}

func TestExplicitResponsesPhaseRequiresPhysicalOutput(t *testing.T) {
	for _, content := range []any{nil, "text", []any{}, []any{map[string]any{"type": "input_text", "text": "x"}}, []any{map[string]any{"type": "output_text"}}, []any{map[string]any{"type": "output_text", "text": nil}}, []any{map[string]any{"type": "refusal", "refusal": ""}}} {
		item := phaseFixture("final_answer", "")
		item["content"] = content
		_, err := buildGenerateOutputFromParsedForAdapter(EndpointResponses, AdapterOpenAIResponses, map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{item}}, false)
		require.ErrorIs(t, err, errInvalidResponsesPhase)
	}
}

func TestLegacyResponsesCompletionReconcilesText(t *testing.T) {
	for _, omitted := range []bool{false, true} {
		for _, partial := range []string{"", "ans"} {
			for _, noCallback := range []bool{false, true} {
				result := &GenerateOutput{}
				var visible strings.Builder
				var callback func(GenerateStreamEvent) error
				if !noCallback {
					callback = func(event GenerateStreamEvent) error { visible.WriteString(event.Delta); return nil }
				}
				item := phaseFixture(nil, "answer")
				if omitted {
					delete(item, "phase")
				}
				require.NoError(t, rememberResponsesPhase(result, item, 0))
				if partial != "" {
					require.NoError(t, applyResponsesTextDeltaEvent(map[string]any{"output_index": 0, "delta": partial}, result, callback))
				}
				require.NoError(t, applyResponsesTextDoneEvent(map[string]any{"output_index": 0, "text": "answer"}, result, "text"))
				event := map[string]any{"response": map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{item}}}
				for i := 0; i < 2; i++ {
					require.NoError(t, applyResponsesCompletedEvent(AdapterOpenAIResponses, "response.completed", event, result, callback))
					require.Equal(t, "answer", result.Text)
				}
				if !noCallback {
					require.Equal(t, "answer", visible.String())
				}
			}
		}
	}
}
func TestSparseNativeCompletionCannotConfirmDeltas(t *testing.T) {
	result := &GenerateOutput{Text: "answer"}
	require.ErrorIs(t, applyResponsesCompletedEvent(AdapterOpenAIResponses, "response.completed", map[string]any{"response": map[string]any{"id": "r"}}, result, nil), errInvalidResponsesEnvelope)
}

func TestDoneReconcilesWithCompletionOutput(t *testing.T) {
	for _, omitted := range []bool{true, false} {
		for _, noCallback := range []bool{true, false} {
			result := &GenerateOutput{}
			item := phaseFixture(nil, "")
			if omitted {
				delete(item, "phase")
			}
			require.NoError(t, rememberResponsesPhase(result, item, 0))
			var visible strings.Builder
			var callback func(GenerateStreamEvent) error
			if !noCallback {
				callback = func(event GenerateStreamEvent) error { visible.WriteString(event.Delta); return nil }
			}
			require.NoError(t, applyResponsesTextDeltaEvent(map[string]any{"output_index": 0, "delta": "ans"}, result, callback))
			require.NoError(t, applyResponsesTextDoneEvent(map[string]any{"output_index": 0, "text": "answer"}, result, "text"))
			require.NoError(t, applyResponsesTextDoneEvent(map[string]any{"output_index": 0, "text": "answer"}, result, "text"))
			require.NoError(t, applyResponsesCompletedEvent(AdapterOpenAIResponses, "response.completed", map[string]any{"response": map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{phaseFixture(nil, "answer")}}}, result, callback))
			require.Equal(t, "answer", result.Text)
			if !noCallback {
				require.Equal(t, "answer", visible.String())
			}
			require.NoError(t, applyResponsesTextDoneEvent(map[string]any{"output_index": 0, "content_index": 1, "text": "answer"}, result, "text"))
			require.Equal(t, "answeranswer", result.Text, "distinct identical content blocks remain distinct")
		}
	}
}

func TestUnphasedCompletionEventSequence(t *testing.T) {
	for _, omitted := range []bool{true, false} {
		for _, noCallback := range []bool{true, false} {
			result := &GenerateOutput{}
			var visible strings.Builder
			var callback func(GenerateStreamEvent) error
			if !noCallback {
				callback = func(event GenerateStreamEvent) error { visible.WriteString(event.Delta); return nil }
			}
			item := phaseFixture(nil, "")
			item["id"] = "m"
			if omitted {
				delete(item, "phase")
			}
			events := []map[string]any{
				{"type": "response.output_item.added", "output_index": 0, "item": item},
				{"type": "response.output_text.delta", "item_id": "m", "output_index": 0, "content_index": 0, "delta": "ans"},
				{"type": "response.output_text.done", "item_id": "m", "output_index": 0, "content_index": 0, "text": "answer"},
				{"type": "response.completed", "response": map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{map[string]any{"id": "m", "type": "message", "content": []any{map[string]any{"type": "output_text", "text": "answer"}}}}}},
			}
			for _, event := range events {
				require.NoError(t, applyResponsesStreamEvent(AdapterOpenAIResponses, "", event, "", result, callback))
			}
			require.Equal(t, "answer", result.Text)
			if !noCallback {
				require.Equal(t, "answer", visible.String())
			}
			require.ErrorIs(t, applyResponsesTextDeltaEvent(map[string]any{"item_id": "m", "output_index": 1, "delta": "x"}, result, callback), errInvalidResponsesPhase)
		}
	}
}

func TestResponsesItemIdentityIsImmutable(t *testing.T) {
	result := &GenerateOutput{}
	item := phaseFixture(nil, "x")
	item["id"] = "first"
	require.NoError(t, rememberResponsesPhase(result, item, 2))
	require.ErrorIs(t, rememberResponsesPhase(result, item, 3), errInvalidResponsesPhase)
	require.NotContains(t, result.responsesPhases, 3)
	other := phaseFixture(nil, "x")
	other["id"] = "second"
	require.ErrorIs(t, rememberResponsesPhase(result, other, 2), errInvalidResponsesPhase)
	require.NotContains(t, result.responsesItemIndexes, "second")
	key, err := responsesTextPartKey(result, map[string]any{"item_id": "first"})
	require.NoError(t, err)
	require.Equal(t, [2]int{2, 0}, key)
	_, err = responsesTextPartKey(result, map[string]any{"item_id": "first", "output_index": 3})
	require.ErrorIs(t, err, errInvalidResponsesPhase)
	key, err = responsesTextPartKey(result, map[string]any{})
	require.NoError(t, err)
	require.Equal(t, [2]int{}, key)
}

func TestResponsesTerminalEvidence(t *testing.T) {
	envelope := map[string]any{"id": "r", "object": "response", "status": "completed", "output": []any{}}
	completed := map[string]any{"response": envelope}
	require.ErrorIs(t, applyResponsesStreamEvent(AdapterOpenAIResponses, "response.completed", completed, "", &GenerateOutput{}, nil), errInvalidResponsesEnvelope)
	retained := &GenerateOutput{Text: "answer"}
	require.ErrorIs(t, applyResponsesStreamEvent(AdapterOpenAIResponses, "response.completed", completed, "", retained, nil), errInvalidResponsesEnvelope)
	require.Equal(t, "answer", retained.Text)
	require.ErrorIs(t, applyResponsesStreamEvent(AdapterOpenAIResponses, "response.incomplete", nil, "", retained, nil), errIncompleteResponsesOutput)
	envelope["error"] = map[string]any{"message": "failed"}
	require.ErrorIs(t, applyResponsesStreamEvent(AdapterOpenAIResponses, "response.completed", completed, "", retained, nil), errInvalidResponsesEnvelope)
}

func TestGenerateRejectsEmptyCompletedResponsesMessage(t *testing.T) {
	server, _ := miniMaxFixtureServer(t, testResponsesEndpointPath, `{"id":"r","object":"response","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":""}]}]}`)
	out, err := newTestProviderClient().Generate(t.Context(), RouteConfig{Protocol: AdapterOpenAIResponses, BaseURL: server.URL + "/v1", APIKey: miniMaxFixtureAPIKey, UpstreamModel: "test"}, GenerateInput{Messages: []Message{{Role: "user", Content: "hello"}}})
	require.ErrorIs(t, err, errInvalidResponsesPhase)
	require.Nil(t, out)
}

func TestNativeResponsesCallValidationScopes(t *testing.T) {
	// OpenRouter and the vendor extension list are not the official output schema.
	alias := map[string]any{"type": "function_call", "id": "vendor-id", "name": "example", "input": map[string]any{}}
	out, err := buildGenerateOutputFromParsedForAdapter(EndpointResponses, AdapterOpenRouterResponses, map[string]any{"output": []any{alias}}, false)
	require.NoError(t, err)
	require.Len(t, out.ToolCalls, 1)
	for _, field := range []string{"output", "tool_calls"} {
		_, err := buildGenerateOutputFromParsedForAdapter(EndpointResponses, AdapterOpenAIResponses, map[string]any{"id": "r", "object": "response", "status": "completed", field: []any{alias}}, false)
		require.ErrorIs(t, err, errInvalidResponsesEnvelope)
	}
}
