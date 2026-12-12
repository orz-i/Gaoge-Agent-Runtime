package harnesshttp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	stdhttp "net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type pauseHTTPModel struct{}

func (pauseHTTPModel) Generate(context.Context, model.Request) (model.Response, error) {
	return model.Response{
		ToolCalls: []tools.Call{{ID: "c1", ToolKey: "browser.exec", Name: "browser_exec", Arguments: json.RawMessage(`{}`)}},
	}, nil
}

func postHarnessJSON(t *testing.T, engine *gin.Engine, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(stdhttp.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestHarnessPauseAndResumeHTTPContract(t *testing.T) {
	rt, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{
			Key: "browser.exec", Name: "browser_exec", Description: "browser tool",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
		Handler: tools.HandlerFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			return tools.UnsentPauseNoEffectResult(req.Call.ID, tools.NewUnsentPauseError(agent.PauseCodeBrowserDisconnected, "disconnected", nil))
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	direct, err := agent.NewRunner(agent.Dependencies{
		Runtime: rt, Model: pauseHTTPModel{}, Catalog: registry, Executor: registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	host, err := harness.NewRunner(harness.Dependencies{
		Runtime: rt, Agent: direct, Store: harness.NewMemoryStore(), Clock: allowanceHTTPClock{},
	})
	if err != nil {
		t.Fatal(err)
	}
	actor := kernel.ActorRef{TenantID: "alice-tenant", ActorID: "alice"}
	paused, err := host.StartAgentTurn(t.Context(), harness.StartRequest{
		HostThread: harness.HostRef{Kind: "conversation", ID: "pause-thread"},
		HostTurn:   harness.HostRef{Kind: "conversation_turn", ID: "pause-turn"},
		Actor:      actor,
		Thread:     kernel.ThreadRef{Kind: "conversation", ID: "pause-thread"},
		Goal:       "run browser task",
		Config:     harness.ConfigSnapshot{AgentSpec: harness.AgentSpec{Model: "model", ToolKeys: []string{"browser.exec"}}},
	})
	if err != nil || paused.Turn.Status != harness.TurnPausedUser {
		t.Fatalf("expected TurnPausedUser, got %+v err=%v", paused.Turn, err)
	}

	owner := newAllowanceHTTPEngine(host, actor)
	wrong := newAllowanceHTTPEngine(host, kernel.ActorRef{TenantID: "alice-tenant", ActorID: "bob"})
	resumePath := "/v1/harness/turns/" + paused.Turn.ID + "/resume"
	pausePath := "/v1/harness/turns/" + paused.Turn.ID + "/pause"

	// Unauthorized actor gets 404 (not 403 leak).
	if rec := postHarnessJSON(t, wrong, resumePath, fmt.Sprintf(`{"expectedTurnRevision":%d}`, paused.Turn.Revision)); rec.Code != stdhttp.StatusNotFound {
		t.Fatalf("wrong actor got %d", rec.Code)
	}
	// Unknown JSON field rejected strictly.
	if rec := postHarnessJSON(t, owner, resumePath, fmt.Sprintf(`{"expectedTurnRevision":%d,"extra":1}`, paused.Turn.Revision)); rec.Code != stdhttp.StatusBadRequest {
		t.Fatalf("strict JSON did not reject unknown field: %d", rec.Code)
	}
	// Stale revision conflicts.
	if rec := postHarnessJSON(t, owner, resumePath, fmt.Sprintf(`{"expectedTurnRevision":%d}`, paused.Turn.Revision+1)); rec.Code != stdhttp.StatusConflict {
		t.Fatalf("stale revision got %d", rec.Code)
	}
	// Valid resume transitions paused_user -> running.
	resumedRec := postHarnessJSON(t, owner, resumePath, fmt.Sprintf(`{"expectedTurnRevision":%d,"steeringNote":"Proceed carefully"}`, paused.Turn.Revision))
	if resumedRec.Code != stdhttp.StatusOK {
		t.Fatalf("resume failed: %d %s", resumedRec.Code, resumedRec.Body.String())
	}
	var resumedBody struct {
		Turn struct {
			Status   string `json:"status"`
			Revision uint64 `json:"revision"`
		} `json:"turn"`
	}
	if err := json.Unmarshal(resumedRec.Body.Bytes(), &resumedBody); err != nil || resumedBody.Turn.Status != "running" {
		t.Fatalf("unexpected resumed body: %s err=%v", resumedRec.Body.String(), err)
	}
	// Pause back from running -> paused_user (idle running, Frontier == "").
	pausedAgainRec := postHarnessJSON(t, owner, pausePath, fmt.Sprintf(`{"expectedTurnRevision":%d,"reason":"user paused"}`, resumedBody.Turn.Revision))
	if pausedAgainRec.Code != stdhttp.StatusOK {
		t.Fatalf("pause failed: %d %s", pausedAgainRec.Code, pausedAgainRec.Body.String())
	}
	var pausedAgainBody struct {
		Turn struct {
			Status string `json:"status"`
		} `json:"turn"`
	}
	if err := json.Unmarshal(pausedAgainRec.Body.Bytes(), &pausedAgainBody); err != nil || pausedAgainBody.Turn.Status != "paused_user" {
		t.Fatalf("unexpected paused body: %s err=%v", pausedAgainRec.Body.String(), err)
	}
}
