package http_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	runtimehttp "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-http"
	agenthttp "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-http/agent"
	harnesshttp "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-http/harness"
	interactionadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/adapters/interaction"
	runfeedadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/adapters/runfeed"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runfeed"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// Only the host and model are scripted. The stores, execution, projections,
// route handlers and SSE writers are the same ones used by HTTP consumers.
type contractHost struct{ actor kernel.ActorRef }

func (h contractHost) ResolvePrincipal(*gin.Context) (kernel.ActorRef, error) { return h.actor, nil }

func (contractHost) HandleInteractionResponse(context.Context, harness.InteractionResponseContext) (harness.InteractionResponseResult, error) {
	return harness.InteractionResponseResult{OutputRefs: []harness.HostRef{{Kind: "document", ID: "doc"}}}, nil
}

func (contractHost) PrepareDelegation(_ context.Context, _ tools.ExecutionRequest, req harness.DelegateRequest) (harness.DelegateRequest, error) {
	req.MemberRevision = "v1"
	req.Agent = agent.StartRequest{Model: "review", MaxModelOutputTokens: 1024, ToolKeys: []string{"lookup"}}
	return req, nil
}

func (contractHost) Generate(_ context.Context, req model.Request) (model.Response, error) {
	if req.Model == "review" && req.Messages[len(req.Messages)-1].Role != model.RoleTool {
		return model.Response{ToolCalls: []tools.Call{{ID: "lookup-1", ToolKey: "lookup", Arguments: json.RawMessage(`{}`)}}}, nil
	}
	return model.Response{Content: "answer", Continue: req.Model == "continue"}, nil
}

func newContractRouter(t *testing.T, host contractHost) (*gin.Engine, *harness.Runner) {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	rt, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	check(err)
	feed, err := runfeed.New(memory.NewRunFeedStore(), runfeed.Options{})
	check(err)
	turnFeed, err := harness.NewTurnFeed(feed)
	check(err)
	store := harness.NewMemoryStore()
	relations, err := runrelation.New(memory.NewRunRelationStore(), rt)
	check(err)
	ledger, err := harness.NewBudgetAuthority(harness.BudgetAuthorityDependencies{
		Runtime: rt, Store: store, Relations: relations, Clock: rt, TurnFeed: turnFeed,
	})
	check(err)
	adapter, err := ledger.Adapter()
	check(err)
	approvals, err := interaction.New(rt)
	check(err)
	policy, err := harness.NewFrozenApprovalPolicy(store, relations)
	check(err)
	registry, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{Key: "lookup", Name: "lookup", InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			return tools.ExecutionResult{Content: json.RawMessage(`true`), Receipt: tools.Receipt{ExecutionID: req.Call.ID, Disposition: "committed"}}, nil
		}),
	}})
	check(err)
	loop, err := agent.NewRunner(agent.Dependencies{
		Runtime: rt, Model: host, Executor: registry, Catalog: registry, BoundedBudget: adapter,
		Approvals: interactionadapter.New(approvals), ApprovalPolicies: []plugin.ApprovalPolicy{policy},
		Observers: []plugin.Observer{runfeedadapter.New(feed)},
	})
	check(err)
	children, err := handoff.New(handoff.Config{Local: loop})
	check(err)
	runner, err := harness.NewRunner(harness.Dependencies{
		Runtime: rt, Store: store, Agent: loop, TurnFeed: turnFeed, Budget: ledger, Catalog: registry,
		Relations: relations, Handoffs: children, DelegationPolicy: host, Interactions: host,
	})
	check(err)
	shared := runtimehttp.NewShared(host, nil, rt, nil)
	router := gin.New()
	runtimehttp.NewModule(runtimehttp.NewHandler(runtimehttp.Dependencies{Runtime: rt, Shared: shared, Feed: feed}),
		agenthttp.NewModule(agenthttp.NewHandler(agenthttp.Dependencies{Runner: loop, Shared: shared})),
		harnesshttp.NewModule(harnesshttp.NewHandler(harnesshttp.Dependencies{Runner: runner, Shared: shared})),
	).RegisterRoutes(router.Group(""))
	return router, runner
}

func TestOpenAPIHTTPResponses(t *testing.T) {
	host := contractHost{kernel.ActorRef{TenantID: "tenant", ActorID: "owner"}}
	router, runner := newContractRouter(t, host)
	request := runtimehttp.OpenAPIRequests(t, router)
	get := func(path string) []byte {
		t.Helper()
		return request(http.MethodGet, path, "", http.StatusOK)
	}
	post := func(path, body string) []byte {
		t.Helper()
		return request(http.MethodPost, path, body, http.StatusOK)
	}

	const start = `{"clientRunID":%q,"model":%q,"maxModelOutputTokens":1024,"thread":{"kind":"test","id":"thread"},"input":{"content":"Answer"}}`
	request(http.MethodPost, "/agent-runs", fmt.Sprintf(start, "done", "direct"), http.StatusAccepted)
	get("/runs/done")
	get("/runs/done/events")
	get("/runs/done/feed")
	active := decodeResponse[runtimehttp.RunSnapshotResponse](t, request(http.MethodPost, "/agent-runs", fmt.Sprintf(start, "active", "continue"), http.StatusAccepted))
	post("/runs/active/cancel", fmt.Sprintf(`{"expectedRevision":%d}`, active.Run.Revision))
	request(http.MethodGet, "/runs/missing", "", http.StatusNotFound)

	turn := harness.StartRequest{
		HostThread: harness.HostRef{Kind: "conversation", ID: "thread"}, HostTurn: harness.HostRef{Kind: "turn", ID: "review"},
		Actor: host.actor, Thread: kernel.ThreadRef{Kind: "conversation", ID: "thread"}, Goal: "Review",
		Config: harness.ConfigSnapshot{
			AgentSpec:    harness.AgentSpec{Model: "review", MaxModelOutputTokens: 1024, ToolKeys: []string{"lookup"}},
			ToolPolicies: []harness.ToolPolicySnapshot{{Key: "lookup", DefinitionVersion: "v1", ApprovalCapability: "per_call", ApprovalMode: "always"}},
			SharedBudget: &budget.Limits{MaxLLMCalls: 10, MaxToolCalls: 5, MaxHostedToolCalls: 3, MaxConcurrentDescendants: 2},
		},
	}
	startTurn := func() harness.Snapshot {
		t.Helper()
		snapshot, err := runner.StartAgentTurn(t.Context(), turn)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	waiting := startTurn()
	path := "/harness/turns/" + waiting.Turn.ID
	get(path + "/state")
	get(path + "/items")
	root, ok := harness.TopLevelInvocation(waiting)
	if !ok || waiting.Session.Actor != host.actor {
		t.Fatal("missing owning Session or root invocation")
	}
	pending := decodeResponse[runtimehttp.RunSnapshotResponse](t, get("/runs/"+root.ExecutionRefID))
	if pending.Checkpoint == nil {
		t.Fatal("missing pending checkpoint")
	}
	const approve = `{"checkpointID":%q,"decision":"approve"}`
	completed := decodeResponse[harnesshttp.SnapshotResponse](t, post(path+"/approval", fmt.Sprintf(approve, pending.Checkpoint.ID)))
	if completed.Output == nil || completed.Budget == nil {
		t.Fatal("missing completed output or budget")
	}
	get(path + "/feed")

	turn.HostTurn.ID, turn.Config.Model = "controls", "continue"
	running := startTurn()
	path = "/harness/turns/" + running.Turn.ID
	paused := decodeResponse[harnesshttp.SnapshotResponse](t, post(path+"/pause", fmt.Sprintf(`{"expectedTurnRevision":%d}`, running.Turn.Revision)))
	post(path+"/resume", fmt.Sprintf(`{"expectedTurnRevision":%d,"steeringNote":"Proceed"}`, paused.Turn.Revision))
	root, ok = harness.TopLevelInvocation(running)
	if !ok {
		t.Fatal("missing root invocation")
	}
	_, err := runner.RequestInteraction(t.Context(), running.Turn.ID, harness.RequestInteraction{
		InvocationID: root.ID, Key: "review", Kind: harness.InteractionChoice, Schema: json.RawMessage(`{"type":"string"}`),
		ApplicationRef: &harness.HostRef{Kind: "app", ID: "review"}, ArtifactRefs: []harness.HostRef{{Kind: "document", ID: "doc"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := decodeResponse[harnesshttp.SnapshotResponse](t, get(path))
	if len(snapshot.Interactions) != 1 {
		t.Fatal("missing interaction")
	}
	post(path+"/interactions/"+snapshot.Interactions[0].ID, `{"response":"yes"}`)

	for _, action := range []string{"approval", "cancel"} {
		created := decodeResponse[harnesshttp.SnapshotResponse](t, post(path+"/subtasks", fmt.Sprintf(`{"memberID":"reviewer","goal":%q}`, action)))
		var task harness.Subtask
		for _, candidate := range created.Subtasks {
			if candidate.Goal == action {
				task = candidate
			}
		}
		if task.Approval == nil || task.Budget == nil {
			t.Fatalf("missing child approval or budget: %+v", task)
		}
		body := `{"reason":"stop"}`
		if action == "approval" {
			body = fmt.Sprintf(approve, task.Approval.CheckpointID)
		}
		post(path+"/subtasks/"+task.ID+"/"+action, body)
	}

	turn.HostTurn.ID, turn.Config.Model = "allowance", "review"
	turn.Config.ToolPolicies[0].ApprovalMode = "never"
	turn.CallAllowance = &agent.CallAllowance{LLMCalls: 1}
	limited := startTurn()
	post("/harness/turns/"+limited.Turn.ID+"/allowance", fmt.Sprintf(`{"expectedTurnRevision":%d,"modelCalls":1}`, limited.Turn.Revision))
}

func decodeResponse[T any](t *testing.T, data []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}
