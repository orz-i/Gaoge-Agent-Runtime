package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

const externalInputKind = "interaction"

const unsentExternalInput = `{"disposition":"not_sent"}`

// A successful adapter outcome cannot impersonate the Runtime's no-send marker.
func isReservedExternalInputOutcome(outcome json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(outcome, &fields) != nil || len(fields) != 1 {
		return false
	}
	var disposition string
	return json.Unmarshal(fields["disposition"], &disposition) == nil && disposition == "not_sent"
}

// LoadExternalInput returns the current attempt for an immutable Host response.
// Only a committed no-send disposition permits moving to a new attempt.
func (r *Runner) LoadExternalInput(ctx context.Context, runID, responseID string, input json.RawMessage) (kernel.Effect, error) {
	if r == nil || runID == "" || responseID == "" || !json.Valid(input) {
		return kernel.Effect{}, ErrInvalidRequest
	}
	id := externalInputKind + ":" + kernel.Digest([2]string{runID, responseID})
	for {
		effect, err := r.runtime.LoadEffect(ctx, id)
		if errors.Is(err, kernel.ErrNotFound) {
			return kernel.Effect{ID: id, RunID: runID, Kind: externalInputKind, Input: input}, err
		}
		if err != nil {
			return kernel.Effect{}, err
		}
		if effect.RunID != runID || effect.Kind != externalInputKind || !bytes.Equal(effect.Input, input) {
			return kernel.Effect{}, kernel.ErrConflict
		}
		// Only the exact bytes emitted by Runtime certify a new attempt.
		if effect.Phase != kernel.EffectConsumed || string(effect.Outcome) != unsentExternalInput {
			return effect, nil
		}
		id = externalInputKind + ":" + kernel.Digest(id)
	}
}

// ResolveExternalInput forwards a Host-authorized response exactly once.
// A committed response may still have an unadvanced child continuation.
func (r *Runner) ResolveExternalInput(ctx context.Context, runID, responseID string, input json.RawMessage, apply func(context.Context) (json.RawMessage, bool, error)) (kernel.Snapshot, bool, error) {
	effect, err := r.LoadExternalInput(ctx, runID, responseID, input)
	if err != nil && !errors.Is(err, kernel.ErrNotFound) {
		return kernel.Snapshot{}, false, err
	}
	source, err := r.runtime.Load(ctx, runID)
	if err != nil {
		return source, false, err
	}
	switch effect.Phase {
	case kernel.EffectConsumed:
		return r.committedExternalInputContinuation(ctx, source, effect)
	case kernel.EffectPending, kernel.EffectRecorded:
		return source, false, kernel.ErrEffectPending
	}
	if apply == nil || source.Run.Kind != RunKind || source.Run.Status != kernel.RunStatusRunning || source.Run.Frontier != "" {
		return source, false, kernel.ErrConflict
	}
	next, err := r.withNativeSegment(ctx, source, func(ctx context.Context, owner *Runner, source kernel.Snapshot) (kernel.Snapshot, error) {
		effect.Phase = kernel.EffectPending
		admitted, err := owner.applyOperationChanges(ctx, source, externalInputMutation(source, "interaction.admitted"), []kernel.EffectChange{{After: effect}}, effect.ID, false)
		if err != nil {
			return source, errors.Join(kernel.ErrEffectPending, err)
		}
		var outcome json.RawMessage
		if err = owner.requireNativeAdmission(ctx, admitted.Run); err == nil {
			var noSend bool
			outcome, noSend, err = apply(ctx)
			if err != nil && !noSend {
				return admitted, errors.Join(kernel.ErrEffectPending, err)
			}
			if err == nil && isReservedExternalInputOutcome(outcome) {
				return admitted, kernel.ErrEffectPending
			}
		}
		if err != nil {
			outcome = json.RawMessage(unsentExternalInput)
		}
		next, commitErr := owner.finishExternalInput(ctx, admitted, effect, outcome)
		return next, errors.Join(err, commitErr)
	})
	return next, err == nil, err
}

// ReconcileExternalInput verifies an outstanding result or returns the exact
// unadvanced child continuation after a committed result.
func (r *Runner) ReconcileExternalInput(ctx context.Context, runID, responseID string, input json.RawMessage, verify func(context.Context) (json.RawMessage, error)) (kernel.Snapshot, bool, error) {
	effect, err := r.LoadExternalInput(ctx, runID, responseID, input)
	if err != nil {
		return kernel.Snapshot{}, false, err
	}
	source, err := r.runtime.Load(ctx, runID)
	if err != nil {
		return source, false, err
	}
	if effect.Phase == kernel.EffectConsumed {
		return r.committedExternalInputContinuation(ctx, source, effect)
	}
	if source.Run.Kind != RunKind || source.Run.Frontier != effect.ID || effect.Phase != kernel.EffectPending || verify == nil {
		return source, false, kernel.ErrEffectPending
	}
	outcome, err := verify(ctx)
	if err != nil || isReservedExternalInputOutcome(outcome) {
		return source, false, errors.Join(kernel.ErrEffectPending, err)
	}
	next, err := r.finishExternalInput(ctx, source, effect, outcome)
	return next, err == nil, err
}

func (r *Runner) committedExternalInputContinuation(ctx context.Context, source kernel.Snapshot, effect kernel.Effect) (kernel.Snapshot, bool, error) {
	if source.Run.Kind != RunKind || source.Run.LogicalParentRunID == "" ||
		source.Run.Status != kernel.RunStatusRunning || source.Run.Frontier != "" || source.EventHead == 0 {
		return source, false, nil
	}
	events, err := r.runtime.ListEvents(ctx, source.Run.ID, source.EventHead-1, 1)
	return source, len(events) == 1 && events[0].Seq == source.EventHead &&
		events[0].Type == "interaction.resolved" && events[0].Message == effect.ID, err
}

func (r *Runner) finishExternalInput(ctx context.Context, source kernel.Snapshot, original kernel.Effect, outcome json.RawMessage) (kernel.Snapshot, error) {
	if !json.Valid(outcome) {
		return source, kernel.ErrEffectPending
	}
	settleCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	finished := original
	finished.Phase = kernel.EffectConsumed
	finished.Outcome = outcome
	mutation := externalInputMutation(source, "interaction.resolved")
	mutation.Events[0].Message = original.ID
	return r.applyOperationChanges(settleCtx, source, mutation, []kernel.EffectChange{{Before: &original, After: finished}}, "", true)
}

func externalInputMutation(s kernel.Snapshot, event string) kernel.Mutation {
	return kernel.Mutation{
		Status: s.Run.Status, State: s.State, Checkpoint: s.Checkpoint,
		Events: []kernel.EventDraft{{Type: event}},
	}
}

func externalInputPending(s kernel.Snapshot) bool {
	return strings.HasPrefix(s.Run.Frontier, externalInputKind+":")
}
