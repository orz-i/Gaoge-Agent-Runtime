package harness_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type childSearchCatalog struct{}

func (childSearchCatalog) Resolve(_ context.Context, key, _ string) (model.HostedTool, bool, error) {
	return model.HostedTool{Key: key, DefinitionVersion: "v1"}, key == "native.search", nil
}

func TestDelegationForwardsAnswerWithoutEmbeddingNativeSearchPages(t *testing.T) {
	const source = "https://example.org/source"
	page, err := json.Marshal(map[string]string{"page": strings.Repeat("large web page ", 20_000)})
	if err != nil {
		t.Fatal(err)
	}
	forwarded := ""
	client := &agentSessionModel{generate: func(q model.Request) (model.Response, error) {
		if q.Model == "search" {
			return model.Response{Content: "verified answer " + source, Citations: []string{source},
				HostedToolCalls: []model.HostedToolCall{{ID: "native-receipt", ToolKey: "native.search", Status: "completed", Output: page}}}, nil
		}
		for _, message := range q.Messages {
			if message.Role == model.RoleTool {
				forwarded = model.TextValue(message.Content)
				return model.Response{Content: "done"}, nil
			}
		}
		return model.Response{ToolCalls: []tools.Call{{ID: "search-child", ToolKey: harness.DelegationToolKey,
			Arguments: json.RawMessage(`{"memberID":"searcher","goal":"verify source"}`)}}}, nil
	}}
	runs := memory.NewStore()
	options := agentSessionOptions(t, runs, harness.NewMemoryStore(), client)
	options.Relations, err = runrelation.New(memory.NewRunRelationStore(), nil)
	if err != nil {
		t.Fatal(err)
	}
	options.HostedTools = childSearchCatalog{}
	options.NamedAgents = []harness.NamedAgent{{MemberID: "searcher", MemberRevision: "v1",
		AgentSpec: harness.AgentSpec{MaxModelOutputTokens: 128, Model: "search", HostedToolGrants: []agent.HostedToolGrant{{Key: "native.search", DefinitionVersion: "v1"}}}}}
	session, err := harness.OpenAgentSession(options)
	if err != nil {
		t.Fatal(err)
	}
	out, err := session.Prompt(t.Context(), "search", "find original evidence")
	for attempts := 0; err == nil && out.Turn.Status == harness.TurnRunning && attempts < 2; attempts++ {
		out, err = session.Resume(t.Context(), "search")
	}
	if err != nil || out.Turn.Status != harness.TurnCompleted || len(out.Subtasks) != 1 {
		t.Fatalf("delegation did not complete: %+v %v", out.Subtasks, err)
	}
	if len(forwarded) > 1024 || !strings.Contains(forwarded, "verified answer") || !strings.Contains(forwarded, "native-receipt") ||
		!strings.Contains(forwarded, source) || strings.Contains(forwarded, "large web page") {
		t.Fatalf("invalid supervisor projection of %d bytes", len(forwarded))
	}
	child, err := runs.Load(t.Context(), out.Subtasks[0].RunID)
	if err != nil || child.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("child source: %+v %v", child.Run, err)
	}
	view, err := agent.ViewState(child)
	if err != nil || len(view.ModelInvocations) != 1 {
		t.Fatalf("child invocation: %+v %v", view, err)
	}
	original, err := agent.ReadModelResponse(t.Context(), options.Runtime, view.ModelInvocations[0])
	if err != nil || len(original.HostedToolCalls) != 1 || string(original.HostedToolCalls[0].Output) != string(page) {
		t.Fatalf("original hosted evidence changed: %v", err)
	}
}
