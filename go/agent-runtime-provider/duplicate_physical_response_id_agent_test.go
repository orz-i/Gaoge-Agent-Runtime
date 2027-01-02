package provider_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	provider "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-provider"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-provider/anthropic"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-provider/openai"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// A completed physical Provider response must not be reused to authorize a
// *different* Agent ModelInvocation, with either an executable new Tool
// Call ID or a known-but-rejected paid completion. These Provider IDs are
// physical request identities, not per-Tool tokens.
func assertPendingOriginalModelEffect(t *testing.T, rt *kernel.Runtime, inv agent.ModelInvocation) {
	t.Helper()
	effect, err := rt.LoadEffect(t.Context(), inv.ID)
	if err != nil || effect.RunID != inv.RunID || effect.Kind != "model" || effect.Phase != kernel.EffectPending || len(effect.Outcome) != 0 {
		t.Fatalf("unknown Model outcome gained durable evidence: %+v %v", effect, err)
	}
}

func TestDuplicatePhysicalProviderCompletionIDNeverAuthorizesNewTool(t *testing.T) {
	for _, tc := range []struct{ kind, second string }{
		{"openai", "tool"}, {"anthropic", "tool"},
		{"openai", "rejected"}, {"anthropic", "rejected"},
	} {
		kind := tc.kind
		t.Run(kind+"/"+tc.second, func(t *testing.T) {
			var requests, effects atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(event, raw string) { _, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw) }
				if kind == "openai" {
					output := `[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"first response"}]}]`
					if n != 1 && tc.second == "tool" {
						output = `[{"type":"function_call","status":"completed","call_id":"second-tool-id","name":"lookup","arguments":"{}"}]`
					}
					body := fmt.Sprintf(`{"object":"response","id":"reused-provider-id","status":"completed","output":%s,"usage":{"input_tokens":17,"output_tokens":5}}`, output)
					send("response.completed", `{"type":"response.completed","response":`+body+`}`)
					return
				}
				send("message_start", `{"type":"message_start","message":{"type":"message","role":"assistant","id":"reused-provider-id","usage":{"input_tokens":17,"output_tokens":0}}}`)
				block := `{"type":"text","text":"first response"}`
				stop := "end_turn"
				if n != 1 && tc.second == "tool" {
					block = `{"type":"tool_use","id":"second-tool-id","name":"lookup","input":{}}`
					stop = "tool_use"
				}
				send("content_block_start", `{"type":"content_block_start","index":0,"content_block":`+block+`}`)
				send("content_block_stop", `{"type":"content_block_stop","index":0}`)
				send("message_delta", fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q},"usage":{"output_tokens":5}}`, stop))
				send("message_stop", `{"type":"message_stop"}`)
			}))
			defer server.Close()
			var client model.Client
			var err error
			if kind == "openai" {
				client, err = newAuditedOpenAIClient(openai.Config{APIKey: "test", Endpoint: server.URL})
			} else {
				client, err = newAuditedAnthropicClient(anthropic.Config{APIKey: "test", Endpoint: server.URL})
			}
			if err != nil {
				t.Fatal(err)
			}
			router, err := provider.NewRouter(kind, provider.Binding{Name: kind, Identity: "duplicate-physical-response-audit", Client: client})
			if err != nil {
				t.Fatal(err)
			}
			registry, err := tools.NewRegistry([]tools.Registration{{
				Definition: tools.Definition{Key: "lookup:v1", Name: "lookup", InputSchema: json.RawMessage(`{"type":"object"}`)},
				Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
					effects.Add(1)
					return tools.ExecutionResult{}, nil
				}),
			}})
			if err != nil {
				t.Fatal(err)
			}
			store, clock := newProviderUnknownStore()
			rt, err := kernel.New(kernel.Dependencies{Store: store, Clock: clock})
			if err != nil {
				t.Fatal(err)
			}
			deps := agent.Dependencies{Runtime: rt, Model: router, Catalog: registry, Executor: registry}
			deps.Clock = clock
			runner, err := agent.NewRunner(deps)
			if err != nil {
				t.Fatal(err)
			}
			run, callErr := runner.StartRun(t.Context(), agent.StartRequest{
				MaxModelOutputTokens: 128,
				ID:                   "duplicate-response-" + kind + "-" + tc.second,
				RequestID:            "duplicate-response-request-" + kind + "-" + tc.second,
				Actor:                kernel.ActorRef{TenantID: "audit", ActorID: "reviewer"},
				Thread:               kernel.ThreadRef{Kind: "conversation", ID: kind + "-" + tc.second},
				Goal:                 "must call lookup", Model: kind + "/audit-model",
				ToolKeys: []string{"lookup:v1"}, RequiredToolKeys: []string{"lookup:v1"},
				Limits: agent.Limits{MaxLLMCalls: 4, MaxToolCalls: 2},
			})
			assertProviderUnknownNoReplay(t, store, clock, deps, run, callErr, func() int64 { return int64(requests.Load())*1000 + int64(effects.Load()) })
			if callErr == nil || run.Run.Status != kernel.RunStatusRunning ||
				requests.Load() != 2 || effects.Load() != 0 {
				t.Fatalf("duplicate physical response authorized new Tool: err=%v status=%s code=%s requests=%d effects=%d",
					callErr, run.Run.Status, run.Run.ErrorCode, requests.Load(), effects.Load())
			}
			persisted, err := rt.Load(t.Context(), run.Run.ID)
			if err != nil {
				t.Fatal(err)
			}
			view, err := agent.ViewState(persisted)
			if err != nil {
				t.Fatal(err)
			}
			if view.Budget.Usage.LLMCalls != 1 || view.Budget.Usage.ToolCalls != 0 ||
				view.Budget.Usage.InputTokens != 17 || view.Budget.Usage.OutputTokens != 5 ||
				len(view.ModelInvocations) != 2 ||
				view.ModelInvocations[0].ProviderResponseID != "reused-provider-id" ||
				view.ModelInvocations[1].Status != agent.ModelInvocationPending ||
				view.ModelInvocations[1].ProviderResponseID != "" {
				t.Fatalf("duplicate physical response reused billed authority: budget=%+v invocations=%+v",
					view.Budget.Usage, view.ModelInvocations)
			}
			assertPendingOriginalModelEffect(t, rt, view.ModelInvocations[1])
		})
	}
}

// A successful response arriving after the call deadline must meet the same
// identity fence before its receipt can be persisted and later resumed.
type delayedSecondClient struct {
	inner model.Client
	calls atomic.Int32
}

func (c *delayedSecondClient) Generate(ctx context.Context, req model.Request) (model.Response, error) {
	response, err := c.inner.Generate(ctx, req)
	if c.calls.Add(1) == 2 {
		<-ctx.Done()
	}
	return response, err
}

func (c *delayedSecondClient) GenerateStream(ctx context.Context, req model.Request, emit func(model.StreamEvent) error) (model.Response, error) {
	response, err := c.inner.(model.StreamingClient).GenerateStream(ctx, req, emit)
	if c.calls.Add(1) == 2 {
		<-ctx.Done()
	}
	return response, err
}

func TestLateDuplicatePhysicalProviderCompletionIDNeverAuthorizesNewTool(t *testing.T) {
	for _, tc := range []struct{ kind, second string }{
		{"openai", "tool"}, {"anthropic", "tool"},
	} {
		kind := tc.kind
		t.Run(kind+"/"+tc.second, func(t *testing.T) {
			var requests, effects atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(event, raw string) { _, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw) }
				if kind == "openai" {
					output := `[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"first response"}]}]`
					if n != 1 && tc.second == "tool" {
						output = `[{"type":"function_call","status":"completed","call_id":"second-tool-id","name":"lookup","arguments":"{}"}]`
					}
					body := fmt.Sprintf(`{"object":"response","id":"reused-provider-id","status":"completed","output":%s,"usage":{"input_tokens":17,"output_tokens":5}}`, output)
					send("response.completed", `{"type":"response.completed","response":`+body+`}`)
					return
				}
				send("message_start", `{"type":"message_start","message":{"type":"message","role":"assistant","id":"reused-provider-id","usage":{"input_tokens":17,"output_tokens":0}}}`)
				block := `{"type":"text","text":"first response"}`
				stop := "end_turn"
				if n != 1 && tc.second == "tool" {
					block = `{"type":"tool_use","id":"second-tool-id","name":"lookup","input":{}}`
					stop = "tool_use"
				}
				send("content_block_start", `{"type":"content_block_start","index":0,"content_block":`+block+`}`)
				send("content_block_stop", `{"type":"content_block_stop","index":0}`)
				send("message_delta", fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q},"usage":{"output_tokens":5}}`, stop))
				send("message_stop", `{"type":"message_stop"}`)
			}))
			defer server.Close()
			var client model.Client
			var err error
			if kind == "openai" {
				client, err = newAuditedOpenAIClient(openai.Config{APIKey: "test", Endpoint: server.URL})
			} else {
				client, err = newAuditedAnthropicClient(anthropic.Config{APIKey: "test", Endpoint: server.URL})
			}
			if err != nil {
				t.Fatal(err)
			}
			router, err := provider.NewRouter(kind, provider.Binding{Name: kind, Identity: "duplicate-physical-response-audit", Client: &delayedSecondClient{inner: client}})
			if err != nil {
				t.Fatal(err)
			}
			registry, err := tools.NewRegistry([]tools.Registration{{
				Definition: tools.Definition{Key: "lookup:v1", Name: "lookup", InputSchema: json.RawMessage(`{"type":"object"}`)},
				Handler: tools.HandlerFunc(func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error) {
					effects.Add(1)
					return tools.ExecutionResult{}, nil
				}),
			}})
			if err != nil {
				t.Fatal(err)
			}
			store, clock := newProviderUnknownStore()
			rt, err := kernel.New(kernel.Dependencies{Store: store, Clock: clock})
			if err != nil {
				t.Fatal(err)
			}
			deps := agent.Dependencies{Runtime: rt, Model: router, Catalog: registry, Executor: registry, Execution: agent.ExecutionPolicy{Model: agent.CallPolicy{Timeout: 500 * time.Millisecond, MaxAttempts: 3}}}
			deps.Clock = clock
			runner, err := agent.NewRunner(deps)
			if err != nil {
				t.Fatal(err)
			}
			run, callErr := runner.StartRun(t.Context(), agent.StartRequest{
				MaxModelOutputTokens: 128,
				ID:                   "duplicate-response-" + kind + "-" + tc.second,
				RequestID:            "duplicate-response-request-" + kind + "-" + tc.second,
				Actor:                kernel.ActorRef{TenantID: "audit", ActorID: "reviewer"},
				Thread:               kernel.ThreadRef{Kind: "conversation", ID: kind + "-" + tc.second},
				Goal:                 "must call lookup", Model: kind + "/audit-model",
				ToolKeys: []string{"lookup:v1"}, RequiredToolKeys: []string{"lookup:v1"},
				Limits: agent.Limits{MaxLLMCalls: 4, MaxToolCalls: 2},
			})
			assertProviderUnknownNoReplay(t, store, clock, deps, run, callErr, func() int64 { return int64(requests.Load())*1000 + int64(effects.Load()) })
			if callErr == nil || run.Run.Status != kernel.RunStatusRunning ||
				requests.Load() != 2 || effects.Load() != 0 {
				t.Fatalf("duplicate physical response authorized new Tool: err=%v status=%s code=%s requests=%d effects=%d",
					callErr, run.Run.Status, run.Run.ErrorCode, requests.Load(), effects.Load())
			}
			persisted, err := rt.Load(t.Context(), run.Run.ID)
			if err != nil {
				t.Fatal(err)
			}
			view, err := agent.ViewState(persisted)
			if err != nil {
				t.Fatal(err)
			}
			if view.Budget.Usage.LLMCalls != 1 || view.Budget.Usage.ToolCalls != 0 ||
				view.Budget.Usage.InputTokens != 17 || view.Budget.Usage.OutputTokens != 5 ||
				len(view.ModelInvocations) != 2 ||
				view.ModelInvocations[0].ProviderResponseID != "reused-provider-id" ||
				view.ModelInvocations[1].Status != agent.ModelInvocationPending ||
				view.ModelInvocations[1].ProviderResponseID != "" {
				t.Fatalf("duplicate physical response reused billed authority: budget=%+v invocations=%+v",
					view.Budget.Usage, view.ModelInvocations)
			}
			assertPendingOriginalModelEffect(t, rt, view.ModelInvocations[1])
		})
	}
}
