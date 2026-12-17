package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKeylessLocalLoopbackOllamaChatAndModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth := r.Header.Get("Authorization"); auth != "" {
			t.Errorf("expected no Authorization header for keyless local endpoint, got %q", auth)
		}

		switch r.URL.Path {
		case "/v1/models":
			if r.Method != http.MethodGet {
				t.Errorf("expected GET /v1/models, got %s", r.Method)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"object": "list",
				"data": [
					{"id": "qwen3:8b", "object": "model", "created": 1740000000, "details": {"family": "qwen3", "parameter_size": "8B"}},
					{"id": "llama3.2:latest", "object": "model", "created": 1727280000, "owned_by": "library"}
				]
			}`))
		case "/v1/chat/completions":
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode chat request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if stream, _ := body["stream"].(bool); !stream {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{
					"id": "chatcmpl-ollama-unary",
					"object": "chat.completion",
					"choices": [{
						"index": 0,
						"message": {
							"role": "assistant",
							"reasoning_content": "plan answer",
							"content": "hello from ollama"
						},
						"finish_reason": "stop"
					}],
					"usage": {"prompt_tokens": 9, "completion_tokens": 4}
				}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			chunks := []string{
				`{"id":"chatcmpl-ollama-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Think 1. "}}]}`,
				`{"id":"chatcmpl-ollama-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"reasoning_content":"Think 2."}}]}`,
				`{"id":"chatcmpl-ollama-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"Hello "}}]}`,
				`{"id":"chatcmpl-ollama-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"local!"}}]}`,
				`{"id":"chatcmpl-ollama-1","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7}}`,
			}
			for _, chunk := range chunks {
				_, _ = w.Write([]byte("data: " + chunk + "\n\n"))
			}
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		case "/v1/responses":
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode responses request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if stream, _ := body["stream"].(bool); !stream {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{
					"id": "resp-local-unary",
					"object": "response",
					"status": "completed",
					"output": [{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "responses ok"}]}],
					"usage": {"input_tokens": 5, "output_tokens": 2}
				}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"stream ok\"}\n\n"))
			_, _ = w.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-local-stream\",\"object\":\"response\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"stream ok\"}]}],\"usage\":{\"input_tokens\":6,\"output_tokens\":3}}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := newTestProviderClient()
	baseURL := server.URL + "/v1"

	// 1. Keyless ListModels for both openai_chat_completions and openai_responses.
	for _, protocol := range []string{AdapterOpenAIChatCompletions, AdapterOpenAIResponses} {
		items, err := client.ListModels(context.Background(), RouteConfig{
			Protocol: protocol,
			BaseURL:  baseURL,
			APIKey:   "",
		})
		requireNoError(t, err, "ListModels("+protocol+"): %v")
		requireEqual(t, len(items), 2, "expected 2 models for %s, got %#v", protocol, items)
		requireEqual(t, items[0].ID, "qwen3:8b", "unexpected model[0].ID: %q", items[0].ID)
		requireEqual(t, items[0].OwnedBy, "", "expected empty OwnedBy when omitted, got %q", items[0].OwnedBy)
		requireEqual(t, items[1].ID, "llama3.2:latest", "unexpected model[1].ID: %q", items[1].ID)
		requireEqual(t, items[1].OwnedBy, "library", "unexpected model[1].OwnedBy: %q", items[1].OwnedBy)
	}

	// 2. Keyless chat completions unary + streaming with text and reasoning_content deltas.
	chatRoute := RouteConfig{
		Protocol:      AdapterOpenAIChatCompletions,
		BaseURL:       baseURL,
		APIKey:        "",
		UpstreamModel: "qwen3:8b",
	}
	chatInput := GenerateInput{
		Messages: []Message{{Role: "user", Content: "hi"}},
	}

	unaryChat, err := client.Generate(context.Background(), chatRoute, chatInput)
	requireNoError(t, err, "chat Generate: %v")
	requireEqual(t, unaryChat.Text, "hello from ollama", "unexpected unary chat text: %q", unaryChat.Text)
	requireCondition(t, unaryChat.Reasoning != nil && unaryChat.Reasoning.Text == "plan answer", "unexpected unary reasoning: %#v", unaryChat.Reasoning)

	var textDeltas []string
	var reasoningDeltas []string
	streamChat, err := client.GenerateStream(context.Background(), chatRoute, chatInput, func(ev GenerateStreamEvent) error {
		if ev.Delta != "" {
			textDeltas = append(textDeltas, ev.Delta)
		}
		if ev.Reasoning != nil && ev.Reasoning.Text != "" {
			reasoningDeltas = append(reasoningDeltas, ev.Reasoning.Text)
		}
		return nil
	})
	requireNoError(t, err, "chat GenerateStream: %v")
	requireEqual(t, strings.Join(reasoningDeltas, ""), "Think 1. Think 2.", "unexpected streamed reasoning deltas: %#v", reasoningDeltas)
	requireEqual(t, strings.Join(textDeltas, ""), "Hello local!", "unexpected streamed text deltas: %#v", textDeltas)
	requireEqual(t, streamChat.Text, "Hello local!", "unexpected final stream text: %q", streamChat.Text)
	requireCondition(t, streamChat.Reasoning != nil && streamChat.Reasoning.Text == "Think 1. Think 2.", "unexpected final stream reasoning: %#v", streamChat.Reasoning)
	requireCondition(t, streamChat.Usage.InputTokens == 11 && streamChat.Usage.OutputTokens == 7, "unexpected stream usage: %#v", streamChat.Usage)

	// 3. Keyless openai_responses unary + streaming.
	responsesRoute := RouteConfig{
		Protocol:      AdapterOpenAIResponses,
		BaseURL:       baseURL,
		APIKey:        "",
		UpstreamModel: "qwen3:8b",
	}
	unaryResp, err := client.Generate(context.Background(), responsesRoute, chatInput)
	requireNoError(t, err, "responses Generate: %v")
	requireEqual(t, unaryResp.Text, "responses ok", "unexpected responses unary text: %q", unaryResp.Text)

	var respDeltas []string
	streamResp, err := client.GenerateStream(context.Background(), responsesRoute, chatInput, func(ev GenerateStreamEvent) error {
		if ev.Delta != "" {
			respDeltas = append(respDeltas, ev.Delta)
		}
		return nil
	})
	requireNoError(t, err, "responses GenerateStream: %v")
	requireEqual(t, strings.Join(respDeltas, ""), "stream ok", "unexpected responses stream deltas: %#v", respDeltas)
	requireEqual(t, streamResp.Text, "stream ok", "unexpected responses final stream text: %q", streamResp.Text)
}
