package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

var errToolIdentityReceiptACK = errors.New("tool receipt commit ACK lost")

type toolIdentityReceiptStore struct {
	kernel.Store
	interruptRun string
	recordedIDs  map[string]string
	blockRead    bool
}

func (s *toolIdentityReceiptStore) Commit(ctx context.Context, id string, rev uint64, mutation kernel.StoreMutation, authority kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	out, revoked, err := s.Store.Commit(ctx, id, rev, mutation, authority)
	if err != nil {
		return out, revoked, err
	}
	for _, change := range mutation.Effects {
		if effect := change.After; effect.Kind == "tool" && effect.Phase == kernel.EffectRecorded {
			s.recordedIDs[id] = effect.ID
			if id == s.interruptRun {
				s.blockRead = true
				return out, revoked, errToolIdentityReceiptACK
			}
		}
	}
	return out, revoked, nil
}

func (s *toolIdentityReceiptStore) Load(ctx context.Context, id string) (kernel.Snapshot, error) {
	if s.blockRead && id == s.interruptRun {
		// Simulate losing access to the Store through the receipt readback.
		s.blockRead = false
		return kernel.Snapshot{}, errors.New("tool receipt readback unavailable")
	}
	return s.Store.Load(ctx, id)
}

func runNativeToolEffectIdentity(t *testing.T, factory nativeEffectStoreFactory) {
	const longRun, toolKey = "tool-long-call", "test.finish"
	const arguments, content = `{ "query": "<original>" }`, `{ "result": "<settled>" }`
	runIDs := []string{"tool-run:side", "tool-run", longRun}
	// The first two pairs have the same colon-delimited concatenation.
	callIDs := map[string]string{runIDs[0]: "finish", runIDs[1]: "side:finish", longRun: strings.Repeat("provider-call-", 16)}
	store, reopen := factory(t)
	fault := &toolIdentityReceiptStore{Store: store, interruptRun: longRun, recordedIDs: make(map[string]string)}
	toolCalls, modelCalls := make(map[string]int), make(map[string]int)
	registry, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{Key: toolKey, Name: "Finish", Terminal: true, InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			toolCalls[req.RunID]++
			if req.Call.ID != callIDs[req.RunID] || req.Call.ToolKey != toolKey || string(req.Call.Arguments) != arguments {
				t.Fatalf("executor received a changed Tool request: %+v", req)
			}
			return tools.ExecutionResult{Content: json.RawMessage(content), Receipt: tools.Receipt{ExecutionID: req.Call.ID, Disposition: "committed"}}, nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	client := nativeModel(func(_ context.Context, req model.Request) (model.Response, error) {
		modelCalls[req.RunID]++
		return model.Response{ToolCalls: []tools.Call{{ID: callIDs[req.RunID], ToolKey: toolKey, Arguments: json.RawMessage(arguments)}}}, nil
	})
	newRunner := func(s kernel.Store) *agent.Runner {
		t.Helper()
		rt, err := kernel.New(kernel.Dependencies{Store: s})
		if err != nil {
			t.Fatal(err)
		}
		runner, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: client, Catalog: registry, Executor: registry})
		if err != nil {
			t.Fatal(err)
		}
		return runner
	}
	ctx := t.Context()
	runner := newRunner(fault)
	for _, runID := range runIDs {
		request := nativeRequest(runID)
		request.ToolKeys = []string{toolKey}
		out, err := runner.StartRun(ctx, request)
		if runID == longRun {
			if !errors.Is(err, errToolIdentityReceiptACK) {
				t.Fatalf("run %q did not reach receipt ACK fault: status=%s err=%v", runID, out.Run.Status, err)
			}
		} else if err != nil || out.Run.Status != kernel.RunStatusCompleted {
			t.Fatalf("run %q did not complete: status=%s err=%v", runID, out.Run.Status, err)
		}
	}
	store = reopen()
	waiting, err := store.Load(ctx, longRun)
	if err != nil || waiting.Run.Status != kernel.RunStatusRunning || waiting.Run.Frontier != fault.recordedIDs[longRun] {
		t.Fatalf("interrupted run lost its receipt frontier: %+v err=%v", waiting.Run, err)
	}
	recorded, err := store.LoadEffect(ctx, waiting.Run.Frontier)
	if err != nil || recorded.Phase != kernel.EffectRecorded || recorded.RunID != longRun {
		t.Fatalf("original Tool receipt did not survive reopen: %+v err=%v", recorded, err)
	}
	done, err := newRunner(store).Resume(ctx, longRun, waiting.Run.Revision)
	if err != nil || done.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("recorded receipt did not complete the run: status=%s err=%v", done.Run.Status, err)
	}
	usedIDs := make(map[string]bool)
	for _, runID := range runIDs {
		id := fault.recordedIDs[runID]
		if id == "" || usedIDs[id] {
			t.Fatalf("run %q reused or lost its Tool effect identity %q", runID, id)
		}
		usedIDs[id] = true
		effect, err := store.LoadEffect(ctx, id)
		var request tools.ExecutionRequest
		var outcome struct{ Result tools.ExecutionResult }
		if err != nil || effect.RunID != runID || effect.Kind != "tool" || effect.Phase != kernel.EffectConsumed ||
			json.Unmarshal(effect.Input, &request) != nil || request.RunID != runID || request.Call.ID != callIDs[runID] || request.Call.ToolKey != toolKey ||
			json.Unmarshal(effect.Outcome, &outcome) != nil || outcome.Result.Receipt.ExecutionID != callIDs[runID] || outcome.Result.Receipt.Disposition != "committed" {
			t.Fatalf("run %q did not retain its original Tool request and receipt: %+v err=%v", runID, effect, err)
		}
		if runID == longRun && (!bytes.Equal(effect.Input, recorded.Input) || !bytes.Equal(effect.Outcome, recorded.Outcome)) {
			t.Fatal("recovery changed the recorded Tool request or receipt")
		}
		if toolCalls[runID] != 1 || modelCalls[runID] != 1 {
			t.Fatalf("run %q dispatched tool %d times and model %d times", runID, toolCalls[runID], modelCalls[runID])
		}
	}
}
