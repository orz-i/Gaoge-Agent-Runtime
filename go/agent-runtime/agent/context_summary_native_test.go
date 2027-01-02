package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type summaryRequiredModel struct {
	*summaryCoreModel
	businessCalls int
}

func (p *summaryRequiredModel) Generate(ctx context.Context, request model.Request) (model.Response, error) {
	response, err := p.summaryCoreModel.Generate(ctx, request)
	if request.OutputContract != nil && request.OutputContract.Name == "working_state_summary" {
		response.ToolCalls = []tools.Call{{ID: "summary-forged-required", ToolKey: "required", Arguments: json.RawMessage(`{}`)}}
		return response, err
	}
	p.businessCalls++
	if p.businessCalls == 1 {
		response.Content = ""
		response.ToolCalls = []tools.Call{{ID: "business-required", ToolKey: "required", Arguments: json.RawMessage(`{}`)}}
	}
	return response, err
}

func TestContextSummaryCannotExecuteOrSatisfyRequiredBusinessTool(t *testing.T) {
	_, rt, ports, base, clock, request := newSummaryCoreFixture(t, nil)
	provider := &summaryRequiredModel{summaryCoreModel: base}
	effects := 0
	registry, err := tools.NewRegistry([]tools.Registration{{Definition: tools.Definition{Key: "required", Name: "required", InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
			if request.Call.ID != "business-required" {
				t.Fatal("summary Tool call escaped the dedicated consumer")
			}
			effects++
			return tools.ExecutionResult{Content: json.RawMessage(`{"ok":true}`), Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: "committed"}}, nil
		})}})
	if err != nil {
		t.Fatal(err)
	}
	bounded, err := NewBoundedContextAdapter(ports.manager, ports)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := NewContextSummaryAdapter(bounded, ports)
	if err != nil {
		t.Fatal(err)
	}
	runner, err := NewRunner(Dependencies{Runtime: rt, Model: provider, Clock: clock, Catalog: registry, Executor: registry,
		ContextSummary: summary})
	if err != nil {
		t.Fatal(err)
	}
	request.ToolKeys, request.RequiredToolKeys = []string{"required"}, []string{"required"}
	snapshot, err := runner.StartRun(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	view, err := ViewState(snapshot)
	if err != nil || effects != 1 || len(provider.calls()) != 3 || view.Budget.Usage.ToolCalls != 1 ||
		view.ModelInvocations[0].SummaryTargetHash != "" || view.ModelInvocations[0].Purpose != ModelInvocationContextSummary {
		t.Fatalf("summary changed required Tool authority: err=%v effects=%d calls=%d usage=%+v", err, effects, len(provider.calls()), view.Budget.Usage)
	}
	for _, message := range view.Messages {
		for _, call := range message.ToolCalls {
			if call.ID == "summary-forged-required" {
				t.Fatal("summary receipt entered executable transcript")
			}
		}
	}
}

func TestContextSummaryPortableOptionsAndContinuationRemainSeparate(t *testing.T) {
	for _, options := range []string{`{"temperature":0.25,"reasoning":{"effort":"none"}}`, `{"context_management":[{"type":"compaction"}]}`, `{"tools":[{"type":"web_search"}]}`, `{"previous_response_id":"opaque"}`, `{"reasoning":{"effort":"none","context_management":true}}`} {
		t.Run(options, func(t *testing.T) {
			runner, _, ports, provider, _, request := newSummaryCoreFixture(t, nil)
			ports.continuation = "business-previous-response"
			request.ModelOptions = json.RawMessage(options)
			if _, err := runner.StartRun(t.Context(), request); err != nil {
				t.Fatal(err)
			}
			calls := provider.calls()
			want := 1
			if summaryStatelessOptions(request.ModelOptions) {
				want = 2
			}
			if len(calls) != want {
				t.Fatalf("unsafe native options reached summary: options=%s calls=%d", options, len(calls))
			}
			for _, call := range calls {
				if string(call.ModelOptions) != options {
					t.Fatal("independent summary modified frozen business options")
				}
				if call.OutputContract != nil && call.OutputContract.Name == "working_state_summary" {
					if call.PreviousResponseID != "" || call.PromptCacheKey != "" {
						t.Fatal("summary inherited business continuation")
					}
				} else if call.PreviousResponseID != ports.continuation {
					t.Fatal("summary response replaced original business continuation")
				}
			}
		})
	}
}

func TestContextSummaryLowLevelUnboundedOutputPolicyFailsBeforeCreation(t *testing.T) {
	runner, rt, _, provider, _, request := newSummaryCoreFixture(t, nil)
	request.MaxModelOutputTokens = 0
	if _, err := runner.StartRun(t.Context(), request); !errors.Is(err, ErrInvalidRequest) || len(provider.calls()) != 0 {
		t.Fatalf("unbounded new summary profile obtained model authority: %v", err)
	}
	if _, err := rt.Load(t.Context(), request.ID); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("invalid new profile created a Run: %v", err)
	}
	request.WorkingStateSummary = nil
	if _, err := runner.StartRun(t.Context(), request); !errors.Is(err, ErrInvalidRequest) || len(provider.calls()) != 0 {
		t.Fatalf("unbounded native Run obtained model authority without summary: %v", err)
	}
}

func TestContextSummaryInputByteCeilingIncludesFinalInvocationID(t *testing.T) {
	runner, _, ports, provider, _, request := newSummaryCoreFixture(t, nil)
	if _, err := runner.StartRun(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	actual := provider.calls()[0]
	withoutID := model.CloneRequest(actual)
	withoutID.InvocationID = ""
	policy := ports.policy
	with, err := ports.manager.AssessModelRequest(t.Context(), actual, ports.window, policy)
	if err != nil {
		t.Fatal(err)
	}
	without, err := ports.manager.AssessModelRequest(t.Context(), withoutID, ports.window, policy)
	if err != nil || with.SerializedBytes <= without.SerializedBytes {
		t.Fatal("fixture did not expose final invocation identity bytes")
	}
	for _, limit := range []int64{without.SerializedBytes, with.SerializedBytes} {
		runner, _, _, provider, _, request := newSummaryCoreFixture(t, nil)
		request.WorkingStateSummary.MaxSerializedBytes = limit
		if _, err := runner.StartRun(t.Context(), request); err != nil {
			t.Fatal(err)
		}
		want := 1
		if limit == with.SerializedBytes {
			want = 2
		}
		if len(provider.calls()) != want {
			t.Fatalf("stricter full request ceiling ignored final ID: limit=%d calls=%d", limit, len(provider.calls()))
		}
	}
}
