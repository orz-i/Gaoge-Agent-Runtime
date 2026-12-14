package harnesshttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	runtimehttp "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-http"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
)

func TestRegisterRoutesAndNilComposition(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("/v1")

	var nilModule *Module
	nilModule.RegisterRoutes(group)
	NewModule(nil).RegisterRoutes(group)
	NewModule(NewHandler(Dependencies{})).RegisterRoutes(nil)

	handler := NewHandler(Dependencies{})
	if handler == nil {
		t.Fatal("NewHandler returned nil")
	}
	NewModule(handler).RegisterRoutes(group)

	routes := engine.Routes()
	if len(routes) != 12 {
		t.Fatalf("route count = %d, routes = %#v", len(routes), routes)
	}
	for _, route := range routes {
		if route.Path == "/v1/harness/commands" {
			t.Fatal("Host-only command discovery still registered in Runtime HTTP")
		}
	}
}

func TestHandlerGuardsUnavailableAndMissingTurnID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("turn unavailable", func(t *testing.T) {
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodGet, "/v1/harness/turns/run-1", nil)
		context.Params = gin.Params{{Key: "turn_id", Value: "run-1"}}

		NewHandler(Dependencies{}).GetTurn(context)
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d", response.Code)
		}
	})

	t.Run("turn id required", func(t *testing.T) {
		response := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(response)
		context.Request = httptest.NewRequest(http.MethodGet, "/v1/harness/turns/", nil)

		NewHandler(Dependencies{Runner: &harness.Runner{}, Shared: &runtimehttp.Shared{}}).GetTurn(context)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", response.Code)
		}
	})
}

func TestHarnessStrictJSONRejectsUnknownAndOversizedBodies(t *testing.T) {
	host, _, paused, _, actor := newAllowanceHTTPFixture(t)
	running, err := host.GrantCallAllowance(t.Context(), paused.Turn.ID, paused.Turn.Revision, agent.CallAllowance{LLMCalls: 1})
	if err != nil || running.Turn.Status != harness.TurnRunning {
		t.Fatalf("could not resume turn: %v", err)
	}
	owner := newAllowanceHTTPEngine(host, actor)
	base := "/v1/harness/turns/" + running.Turn.ID
	for _, tc := range []struct{ path, body string }{
		{"/approval", `{"decision":"approve","checkpointID":"check-1"}`},
		{"/interactions/interaction-1", `{"response":{"choice":"yes"}}`},
		{"/subtasks", `{"memberID":"member-1","goal":"inspect"}`},
		{"/subtasks/task-1/cancel", `{"reason":"stop"}`},
		{"/subtasks/task-1/approval", `{"decision":"reject","checkpointID":"check-1"}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			unknown := strings.TrimSuffix(tc.body, "}") + `,"extra":true}`
			rec := postHarnessJSON(t, owner, base+tc.path, unknown)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"request.invalid_json"`) {
				t.Fatalf("unknown field: %d %s", rec.Code, rec.Body)
			}
			// Valid JSON plus trailing whitespace is exactly one byte over the limit.
			oversized := tc.body + strings.Repeat(" ", (8<<20)+1-len(tc.body))
			rec = postHarnessJSON(t, owner, base+tc.path, oversized)
			if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), `"code":"request.body_too_large"`) {
				t.Fatalf("oversized body: %d %s", rec.Code, rec.Body)
			}
		})
	}
}
