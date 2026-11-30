package kernel

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestOriginalEffectIdentityAndConsumption(t *testing.T) {
	pending := Effect{ID: "original", RunID: "root", Kind: "tool", Input: json.RawMessage(`{"call":"original"}`), Phase: EffectPending}
	if err := PlanEffect(nil, EffectChange{After: pending}, pending.RunID, true); !errors.Is(err, ErrExecutionRequired) {
		t.Fatalf("receipt recovery admitted a new operation: %v", err)
	}
	if err := PlanEffect(nil, EffectChange{After: pending}, pending.RunID, false); err != nil {
		t.Fatal(err)
	}
	recorded := pending
	recorded.Phase, recorded.Outcome = EffectRecorded, json.RawMessage(`{"receipt":"original"}`)
	foreign := recorded
	foreign.Input = json.RawMessage(`{"call":"foreign"}`)
	if err := PlanEffect(&pending, EffectChange{Before: &pending, After: foreign}, pending.RunID, true); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("another request adopted the original admission: %v", err)
	}
	if err := PlanEffect(&pending, EffectChange{Before: &pending, After: recorded}, pending.RunID, true); err != nil {
		t.Fatal(err)
	}
	consumed := recorded
	consumed.Phase = EffectConsumed
	changed := consumed
	changed.Outcome = json.RawMessage(`{"receipt":"foreign"}`)
	if err := PlanEffect(&recorded, EffectChange{Before: &recorded, After: changed}, pending.RunID, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("consumption replaced the original receipt: %v", err)
	}
	if err := PlanEffect(&recorded, EffectChange{Before: &recorded, After: consumed}, pending.RunID, false); err != nil {
		t.Fatal(err)
	}
	if err := PlanEffect(&consumed, EffectChange{Before: &consumed, After: consumed}, pending.RunID, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("consumed operation reopened: %v", err)
	}
}
