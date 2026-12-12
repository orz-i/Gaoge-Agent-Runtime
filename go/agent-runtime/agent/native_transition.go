package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/internal/featurecontrol"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func (r *Runner) recordModelReceipt(ctx context.Context, s kernel.Snapshot, m kernel.Mutation, inv ModelInvocation, response model.Response) (kernel.Snapshot, error) {
	if !validModelInvocationReceipt(inv, response) {
		return s, ErrInvalidModelResponse
	}
	original, err := r.originalModelEffect(ctx, s.Run.ID, inv)
	if err != nil || original.Phase != kernel.EffectPending || s.Run.Frontier != original.ID {
		return s, errors.Join(ErrModelOutcomeUnknown, err)
	}
	seal, err := jsoncontract.SealOpaque(modelEffectEvidence, response)
	if err != nil {
		return s, err
	}
	recorded := original
	recorded.Phase = kernel.EffectRecorded
	recorded.Outcome, err = json.Marshal(modelEffectReceipt{Response: response, ErrorCode: inv.ErrorCode, Evidence: &seal})
	if err != nil {
		return s, err
	}
	next, err := r.applyOperationChanges(ctx, s, m, []kernel.EffectChange{{Before: &original, After: recorded}}, original.ID, true)
	if errors.Is(err, kernel.ErrConflict) {
		if latest, latestState, ok := r.reloadForReceiptConflict(ctx, s.Run.ID, original.ID); ok {
			if active, hasActive := activeModelInvocation(latestState); hasActive && active.ID == inv.ID && active.Status == ModelInvocationPending && active.DispatchAttempt == inv.DispatchAttempt {
				if replaceLastModelInvocation(&latestState, inv) {
					if reencoded, encErr := encodeState(latestState); encErr == nil {
						m.Status = latest.Run.Status
						m.State = reencoded
						m.Checkpoint = latest.Checkpoint
						return r.applyOperationChanges(ctx, latest, m, []kernel.EffectChange{{Before: &original, After: recorded}}, original.ID, true)
					}
				}
			}
		}
	}
	return next, err
}

func (r *Runner) commitNativeTransition(ctx context.Context, s kernel.Snapshot, m kernel.Mutation) (kernel.Snapshot, error) {
	before, err := decodeState(s.State)
	if err != nil {
		return s, err
	}
	after, err := decodeState(m.State)
	if err != nil {
		return s, err
	}
	var changes []kernel.EffectChange
	frontier := s.Run.Frontier
	put := func(old kernel.Effect, e error, next kernel.Effect) error {
		if errors.Is(e, kernel.ErrNotFound) {
			if next.Phase != kernel.EffectPending {
				return kernel.ErrEffectPending
			}
			changes = append(changes, kernel.EffectChange{After: next})
			frontier = next.ID
			return nil
		}
		if e != nil {
			return e
		}
		// Immutable admitted bytes survive request compaction after consumption.
		next.Input = old.Input
		if old.Phase == next.Phase {
			return nil
		}
		if next.Phase == kernel.EffectConsumed && old.Phase == kernel.EffectRecorded {
			next.Outcome = old.Outcome
		}
		changes = append(changes, kernel.EffectChange{Before: &old, After: next})
		if next.Phase == kernel.EffectConsumed && frontier == next.ID {
			frontier = ""
		}
		return nil
	}
	// Earlier invocations are immutable consumed history, not hot effects.
	for _, v := range after.ModelInvocations[max(0, len(after.ModelInvocations)-1):] {
		if v.DispatchAttempt == 0 {
			continue
		}
		kind := "model"
		if v.Purpose == ModelInvocationContextSummary {
			kind = "summary"
		}
		input, _ := json.Marshal(v.Request)
		if v.SamplingPlan != nil {
			input, _ = json.Marshal(v.SamplingPlan.request(v.Request))
		}
		e := kernel.Effect{ID: v.ID, RunID: s.Run.ID, Kind: kind, Input: input, Phase: kernel.EffectPending}
		switch v.Status {
		case ModelInvocationPending:
		case ModelInvocationCompleted:
			e.Phase = kernel.EffectRecorded
		case ModelInvocationConsumed:
			e.Phase = kernel.EffectConsumed
		}
		old, e2 := r.runtime.LoadEffect(ctx, v.ID)
		if previous, ok := activeModelInvocation(before); ok && previous.ID == v.ID && previous.DispatchAttempt != 0 && e2 != nil {
			return s, errors.Join(ErrModelOutcomeUnknown, e2)
		}
		if e2 == nil && old.Phase == kernel.EffectConsumed {
			continue
		}
		if old.Phase == kernel.EffectPending && e.Phase != kernel.EffectPending {
			return s, ErrModelOutcomeUnknown
		}
		if err = put(old, e2, e); err != nil {
			return s, err
		}
	}
	// Tool intent and original result use exactly the same transaction as its
	// native reservation. Deferred child waits remain pending, not terminal ACKs.
	ids := map[string]tools.Call{}
	for _, st := range []runState{before, after} {
		for _, c := range st.PendingCalls {
			if c.ID == st.ToolDispatchID || st.toolReturn(c.ID) != nil {
				ids[c.ID] = c
			}
		}
	}
	for id, call := range ids {
		q := tools.ExecutionRequest{RunID: s.Run.ID, Call: tools.CloneCall(call)}
		known := before.ToolDispatchID == id || before.toolReturn(id) != nil
		e := kernel.Effect{ID: after.toolEffectID(s.Run.ID, id), RunID: s.Run.ID, Kind: "tool", Phase: kernel.EffectPending}
		if known {
			e.ID = before.toolEffectID(s.Run.ID, id)
		}
		old, loadErr := r.runtime.LoadEffect(ctx, e.ID)
		if loadErr == nil && !known {
			return s, ErrToolReceiptMismatch
		}
		if known && loadErr != nil {
			return s, errors.Join(ErrToolOutcomeUnknown, loadErr)
		}
		if old.Phase == kernel.EffectConsumed {
			if after.ToolDispatchID == id {
				return s, ErrToolReceiptMismatch
			}
			continue
		}
		if old.Phase == kernel.EffectRecorded {
			e.Phase = kernel.EffectRecorded
			e.Outcome = old.Outcome
		}
		pending := false
		for _, c := range after.PendingCalls {
			pending = pending || c.ID == id
		}
		if !pending {
			if loadErr != nil {
				return s, kernel.ErrEffectPending
			}
			e.Phase = kernel.EffectConsumed
			e.Outcome = old.Outcome
			if old.Phase == kernel.EffectPending {
				// A transcript, even a terminal one, is not the original Tool
				// return. Every physical result must first be recorded verbatim.
				return s, kernel.ErrEffectPending
			}
		}
		if errors.Is(loadErr, kernel.ErrNotFound) && after.ToolDispatchID != id && !known {
			continue
		}
		if !known {
			e.Input, err = encodeToolEffectRequest(q)
			if err != nil {
				return s, err
			}
		}
		if err = put(old, loadErr, e); err != nil {
			return s, err
		}
	}
	if after.ToolDispatchID != "" {
		frontier = after.toolEffectID(s.Run.ID, after.ToolDispatchID)
	} else if v, ok := activeModelInvocation(after); ok && v.DispatchAttempt != 0 {
		frontier = v.ID
	} else if frontier == "" {
		for _, entry := range after.ToolReturns {
			frontier = after.toolEffectID(s.Run.ID, entry.CallID)
			break
		}
	}
	return r.applyOperationChanges(ctx, s, m, changes, frontier, false)
}

func (r *Runner) applyOperationChanges(ctx context.Context, s kernel.Snapshot, m kernel.Mutation, changes []kernel.EffectChange, frontier string, receiptOnly bool) (kernel.Snapshot, error) {
	proof := featurecontrol.Seal(s.Run.ID, s.Run.Revision, "agent_effect_transition", kernel.Digest(s), m.State, kernel.EffectTransitionTarget(m, changes, frontier))
	out, err := r.runtime.ApplyEffects(ctx, s, m, changes, frontier, proof, receiptOnly)
	if err != nil {
		// A failed admission ACK is never permission to send. Another caller
		// may have won the same source CAS; only original results are replayed.
		for _, change := range changes {
			if change.Before == nil {
				return s, err
			}
		}
		// Recover only the exact already-committed target after lost ACK. This
		// observation never permits another physical callback.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		actual, readErr := r.runtime.Load(readCtx, s.Run.ID)
		if readErr != nil || actual.Run.Revision != s.Run.Revision+1 ||
			actual.Run.Status != m.Status || actual.Run.ErrorCode != strings.TrimSpace(m.ErrorCode) ||
			actual.Run.ErrorDetail != strings.TrimSpace(m.ErrorDetail) || actual.Run.Frontier != frontier ||
			actual.EventHead != s.EventHead+int64(len(m.Events)) || !reflect.DeepEqual(actual.State, m.State) ||
			!reflect.DeepEqual(actual.Result, m.Result) || !reflect.DeepEqual(actual.Checkpoint, m.Checkpoint) {
			return out, err
		}
		for _, change := range changes {
			effect, effectErr := r.runtime.LoadEffect(readCtx, change.After.ID)
			if effectErr != nil || !reflect.DeepEqual(effect, change.After) {
				return out, err
			}
		}
		return actual, nil
	}
	return out, err
}
