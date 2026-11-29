package kernel

import (
	"context"
	"encoding/json"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
)

// An original approval control CAS commits its decision and the original
// physical Grant correlation together. Later Tool/Model reducers may remove
// the resolved Checkpoint; this journal fact remains authoritative.
const approvalDispatchEvent = "kernel.approval.dispatch_committed"

type approvalDispatchFact struct {
	SourceRevision uint64           `json:"sourceRevision"`
	Decision       ApprovalDecision `json:"decision"`
}

func (r *Runtime) stampApprovalDispatch(current Snapshot, next *StoreMutation) error {
	var response struct {
		Decision string `json:"decision"`
		Comment  string `json:"comment,omitempty"`
	}
	if next.Record.Checkpoint == nil || jsoncontract.ValidateUniqueJSONObject(next.Record.Checkpoint.Response) != nil || json.Unmarshal(next.Record.Checkpoint.Response, &response) != nil {
		return ErrInvalidInput
	}
	decision := ApprovalDecision{CheckpointID: next.Record.Checkpoint.ID, Decision: response.Decision, Comment: response.Comment}
	if !decision.Valid() {
		return ErrInvalidInput
	}
	raw, err := json.Marshal(approvalDispatchFact{SourceRevision: current.Run.Revision, Decision: decision})
	if err != nil {
		return err
	}
	next.Events = append(next.Events, EventDraft{Type: approvalDispatchEvent, Message: decision.CheckpointID, Data: raw})
	return nil
}

// NativeApprovalDecisions observes only approval facts committed by native
// commands without a Host dispatch Item. Other approval projections retain
// their original external/legacy contract.
func (r *Runtime) NativeApprovalDecisions(ctx context.Context, source Snapshot) ([]ApprovalDecision, error) {
	var decisions []ApprovalDecision
	seen := map[string]bool{}
	err := r.visitCommittedApprovals(ctx, source, func(grant string, decision ApprovalDecision) error {
		if seen[decision.CheckpointID] {
			return ErrExecutionConflict
		}
		seen[decision.CheckpointID] = true
		decisions = append(decisions, decision)
		return nil
	})
	return decisions, err
}

func (r *Runtime) visitCommittedApprovals(ctx context.Context, source Snapshot, visit func(string, ApprovalDecision) error) error {
	if r == nil || ctx == nil || source.Run.ID == "" {
		return ErrInvalidInput
	}
	var after int64
	for after < source.EventHead {
		events, err := r.ListEvents(ctx, source.Run.ID, after, 512)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return ErrApplyOutcomeUnknown
		}
		for _, event := range events {
			if event.Seq != after+1 {
				return ErrApplyOutcomeUnknown
			}
			after = event.Seq
			if after > source.EventHead {
				break
			}
			if event.Type != approvalDispatchEvent {
				continue
			}
			var fact approvalDispatchFact
			if jsoncontract.ValidateUniqueJSONObject(event.Data) != nil || json.Unmarshal(event.Data, &fact) != nil || fact.SourceRevision == 0 || fact.SourceRevision >= source.Run.Revision || !fact.Decision.Valid() {
				return ErrExecutionConflict
			}
			if err = visit(event.Message, fact.Decision); err != nil {
				return err
			}
		}
	}
	return nil
}

type ApprovalDecision struct{ CheckpointID, Decision, Comment string }

func (d ApprovalDecision) Valid() bool {
	return d.CheckpointID != "" && (d.Decision == "approve" || d.Decision == "reject")
}
