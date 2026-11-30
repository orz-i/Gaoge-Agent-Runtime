package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func TestTaskDraftReceiptScopeKnown(t *testing.T) {
	config := scriptedSettings(t)
	state := &taskState{store: harness.NewMemoryStore(), clock: &demoClock{now: time.Now().UTC()}, source: defaultSource(), sampleID: "scope-bounded"}
	base := memory.NewStoreWithExecutionClock(state.clock)
	fault := &interruptStore{Store: base}
	var actual kernel.Snapshot
	var originalLease kernel.ExecutionLease
	var originalReceipt kernel.Effect
	observations := 0
	fault.observe = func(ctx context.Context, lease kernel.ExecutionLease, snapshot kernel.Snapshot) error {
		if err := observeDraftOwnerExclusion(ctx, base, state, lease, snapshot); err != nil {
			return err
		}
		observations++
		actual = snapshot
		originalLease = lease
		var err error
		originalReceipt, err = base.LoadEffect(ctx, snapshot.Run.Frontier)
		return err
	}
	first, err := compose(fault, state, scriptedModel{}, config, "original-owner", harness.TranscriptSourceFunc(initialTranscript))
	if err != nil {
		t.Fatal(err)
	}
	initial, startErr := first.Prompt(t.Context(), hostTurnID, taskPrompt)
	if !fault.fired.Load() || fault.hits.Load() != 1 || observations != 1 || actual.Run.Status != kernel.RunStatusRunning || originalReceipt.Phase != kernel.EffectRecorded {
		t.Fatalf("receipt/fence cut missed: hits=%d observations=%d err=%v", fault.hits.Load(), observations, startErr)
	}
	// The actual third Model and non-idempotent handler have already returned.
	// Check the original receipt against the handler's saved full answer,
	// CallID and disposition before the Agent consumes it.
	state.mu.Lock()
	drafts := append([]taskAnswer(nil), state.drafts...)
	executions := append([]toolExecution(nil), state.executions...)
	state.mu.Unlock()
	if len(drafts) != 1 || len(executions) != 3 || executions[2].key != draftKey || !executions[2].committed {
		t.Fatal("missing original physical draft execution")
	}
	var persisted struct{ Result tools.ExecutionResult }
	if err = json.Unmarshal(originalReceipt.Outcome, &persisted); err != nil {
		t.Fatal(err)
	}
	expectedContent, err := json.Marshal(drafts[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(persisted.Result.Content) != string(expectedContent) ||
		persisted.Result.Receipt.ExecutionID != executions[2].callID ||
		persisted.Result.Receipt.Disposition != "committed" {
		t.Fatalf("durable full Tool result/source differs: %+v", persisted)
	}
	events, err := base.ListEvents(t.Context(), actual.Run.ID, actual.EventHead-1, 1)
	if err != nil || len(events) != 1 || events[0].Type != "tool.receipt_recovered" || events[0].Message != executions[2].callID {
		t.Fatalf("wrong fault journal: %v", err)
	}
	before := state.counts()
	committed := state.committedExecutions()
	if before.models != 3 || before.drafts != 1 || before.lookups != 1 || before.reads != 1 {
		t.Fatalf("wrong interruption sequence: %+v", before)
	}
	if !onlyExpectedDraftInterruption(startErr, 0) {
		t.Fatalf("bounded interruption not precise: %v", startErr)
	}
	if err = base.CheckExecution(t.Context(), actual.Run.ID, &originalLease); !errors.Is(err, kernel.ErrExecutionConflict) {
		t.Fatalf("old computation lease was not released: %v", err)
	}
	reopened, err := compose(base, state, scriptedModel{}, config, "fresh-owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	completed, err := reopened.Resume(t.Context(), hostTurnID)
	if err != nil {
		t.Fatal(err)
	}
	runID, err := rootRunID(completed)
	if err != nil || runID != actual.Run.ID || completed.Turn.ID != initial.Turn.ID {
		t.Fatal("continuation changed original identity")
	}
	if _, err = verifyTask(t.Context(), state, config, completed); err != nil {
		t.Fatal(err)
	}
	consumed, err := base.LoadEffect(t.Context(), originalReceipt.ID)
	if err != nil || consumed.Phase != kernel.EffectConsumed || !reflect.DeepEqual(consumed.Outcome, originalReceipt.Outcome) {
		t.Fatalf("original receipt was not consumed exactly once: %+v %v", consumed, err)
	}
	after := state.counts()
	if after.models != 4 || after.tools != before.tools || after.drafts != 1 || !reflect.DeepEqual(committed, state.committedExecutions()) {
		t.Fatalf("fourth-model receipt continuation changed: %+v", after)
	}
	repeated, err := reopened.Resume(t.Context(), hostTurnID)
	if err != nil || repeated.Turn.Revision != completed.Turn.Revision || state.counts() != after {
		t.Fatalf("terminal Resume changed evidence: %v", err)
	}
}
func TestTaskRecoveryProfileDescribesActualInFlightObservation(t *testing.T) {
	profile := baselineProfile("openai")
	if profile.OracleVersion != "evidence-draft-recovery-v2" || profile.Recovery != "in-process-known-receipt-continuation" {
		t.Fatalf("stale recovery metadata: %+v", profile)
	}
}
