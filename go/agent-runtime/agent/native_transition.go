package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/internal/callbackscope"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/internal/featurecontrol"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func (r *Runner) commitNativeTransition(ctx context.Context, s kernel.Snapshot, m kernel.Mutation) (kernel.Snapshot, error) {
	return r.commitOperationTransition(ctx, s, m, false)
}

// The normal reducer determines admit/record/consume from the actual original
// operation state. No enclosing callback has a durable lifecycle to retire.
func (r *Runner) commitOperationTransition(ctx context.Context, s kernel.Snapshot, m kernel.Mutation, receiptOnly bool) (kernel.Snapshot, error) {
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
	put := func(next kernel.Effect) error {
		old, e := r.runtime.LoadEffect(ctx, next.ID)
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
		if v.Status == ModelInvocationCompleted || v.Status == ModelInvocationConsumed {
			e.Phase = kernel.EffectRecorded
			e.Outcome, _ = json.Marshal(v)
			if v.Status == ModelInvocationConsumed && (kind != "summary" || v.SummaryTargetHash != "" || summaryConsumedEvent(m.Events, v.ID)) {
				e.Phase = kernel.EffectConsumed
			}
		}
		old, e2 := r.runtime.LoadEffect(ctx, v.ID)
		if e2 == nil && old.Phase == kernel.EffectConsumed {
			continue
		}
		if err = put(e); err != nil {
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
		input, _ := json.Marshal(q)
		e := kernel.Effect{ID: "tool:" + s.Run.ID + ":" + id, RunID: s.Run.ID, Kind: "tool", Input: input, Phase: kernel.EffectPending}
		old, loadErr := r.runtime.LoadEffect(ctx, e.ID)
		if old.Phase == kernel.EffectConsumed {
			if after.ToolDispatchID == id {
				return s, ErrToolReceiptMismatch
			}
			continue
		}
		if entry := after.toolReturn(id); entry != nil && entry.Outcome != nil {
			e.Phase = kernel.EffectRecorded
			e.Outcome, _ = json.Marshal(entry.Outcome)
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
		if loadErr != nil && after.ToolDispatchID != id {
			continue
		}
		if err = put(e); err != nil {
			return s, err
		}
	}
	if after.ToolDispatchID != "" {
		frontier = "tool:" + s.Run.ID + ":" + after.ToolDispatchID
	} else if v, ok := activeModelInvocation(after); ok && v.DispatchAttempt != 0 {
		frontier = v.ID
	} else if frontier == "" {
		for _, entry := range after.ToolReturns {
			frontier = "tool:" + s.Run.ID + ":" + entry.CallID
			break
		}
	}
	if len(changes) == 0 && frontier == s.Run.Frontier {
		if receiptOnly {
			return s, kernel.ErrEffectPending
		}
	}
	proof := featurecontrol.Seal(s.Run.ID, s.Run.Revision, "agent_effect_transition", kernel.Digest(s), m.State, kernel.EffectTransitionTarget(m, changes, frontier))
	// Recording an actual original return is not execution. An expired or
	// replaced computation lease must not discard its model/tool receipt.
	originalReturn := len(changes) > 0 && m.Status == s.Run.Status
	for _, change := range changes {
		originalReturn = originalReturn && change.Before != nil && change.Before.Phase == kernel.EffectPending && change.After.Phase == kernel.EffectRecorded
	}
	receiptOnly = receiptOnly || originalReturn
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
		actual, readErr := r.runtime.Load(context.WithoutCancel(ctx), s.Run.ID)
		if readErr == nil && actual.Run.Revision == s.Run.Revision+1 && actual.Run.Status == m.Status && reflect.DeepEqual(actual.State, m.State) && actual.Run.Frontier == frontier {
			return actual, nil
		}
	}
	return out, err
}

func summaryConsumedEvent(events []kernel.EventDraft, id string) bool {
	for _, e := range events {
		if e.Type == EventContextSummaryConsumed && e.Message == id {
			return true
		}
	}
	return false
}

func (r *Runner) nativeRunBudget(ctx context.Context, id string) *runBudgetAdmission {
	a := r.boundedBudget
	if a == nil {
		return nil
	}
	frame, _ := callbackscope.RunCall(ctx).(*nativeRunAdmission)
	if frame == nil || frame.invocation.RunID != id {
		return nil
	}
	bound := frame.budget.Load()
	if bound == nil || bound.adapter != a || bound.ledger.ID == "" {
		return nil
	}
	return bound
}
