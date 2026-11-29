package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func approvalCallKey(call tools.Call) string {
	seal, err := jsoncontract.SealOpaque("agent-tool-approval-call-v1", call)
	if err != nil {
		return ""
	}
	return seal.Digest
}

func approvalSourceDigest(q tools.ExecutionRequest, checkpoint *kernel.Checkpoint) string {
	source := "not-required"
	if checkpoint != nil {
		source = "approved-checkpoint"
	}
	seal, err := jsoncontract.SealOpaque("agent-tool-approval-source-v1", struct {
		Source     string
		Request    tools.ExecutionRequest
		Checkpoint *kernel.Checkpoint
	}{source, q, checkpoint})
	if err != nil {
		return ""
	}
	return seal.Digest
}

func durableApprovalSource(s kernel.Snapshot, state runState, call tools.Call) string {
	request := tools.ExecutionRequest{RunID: s.Run.ID, Call: call}
	if approvedPendingCall(s, state) {
		pending, ok := nextPendingCall(state)
		if ok && approvalCallKey(pending) == approvalCallKey(call) {
			return approvalSourceDigest(request, s.Checkpoint)
		}
	}
	if a := state.ToolAdmission; a.authorized(call) && a.ApprovalDigest == approvalSourceDigest(request, nil) {
		return a.ApprovalDigest
	}
	return ""
}

// pendingToolApproval binds a durable approval to one precise Tool call and
// the checkpoint presented to the approver, never an entire batch.
type pendingToolApproval struct {
	CheckpointID    string `json:"checkpointID"`
	CallID          string `json:"callID"`
	ToolKey         string `json:"toolKey"`
	ArgumentsDigest string `json:"argumentsDigest"`
	PayloadDigest   string `json:"payloadDigest"`
}

// toolAdmission is the durable pre-dispatch authority for exactly one
// unsent/current Call. Evaluating is a fence, required is a restriction,
// and authorized is the committed decision (not physical permission).
type toolAdmission struct {
	CallID         string `json:"callID"`
	CallDigest     string `json:"callDigest"`
	Phase          string `json:"phase"`
	ApprovalDigest string `json:"approvalDigest,omitempty"`
	BudgetBound    bool   `json:"budgetBound,omitempty"`
	LedgerID       string `json:"ledgerID,omitempty"`
}

const (
	toolAdmissionEvaluating = "evaluating"
	toolAdmissionRequired   = "required"
	toolAdmissionAuthorized = "authorized"

	toolAdmissionUnsent = "unsent"
)

func newToolAdmission(call tools.Call, phase string) *toolAdmission {
	return &toolAdmission{CallID: call.ID, CallDigest: approvalCallKey(call), Phase: phase}
}
func (a *toolAdmission) matches(call tools.Call) bool {
	return a != nil && a.CallID != "" && a.CallID == call.ID && validBindingFingerprint(a.CallDigest) && a.CallDigest == approvalCallKey(call)
}
func (a *toolAdmission) authorized(call tools.Call) bool {
	return a.matches(call) && a.Phase == toolAdmissionAuthorized
}
func validToolAdmission(state runState) bool {
	a := state.ToolAdmission
	if a == nil {
		return true
	}
	positive := a.Phase == toolAdmissionAuthorized
	unsent := a.Phase == toolAdmissionUnsent
	if (!positive && !unsent && a.Phase != toolAdmissionEvaluating && a.Phase != toolAdmissionRequired) ||
		(!positive && !unsent && (a.ApprovalDigest != "" || a.BudgetBound || state.ToolDispatchID == a.CallID)) ||
		(unsent && state.ToolDispatchID == a.CallID) ||
		(a.ApprovalDigest != "" && !validBindingFingerprint(a.ApprovalDigest)) ||
		(!a.BudgetBound && a.LedgerID != "") || a.LedgerID != strings.TrimSpace(a.LedgerID) {
		return false
	}

	if state.PendingApproval != nil && ((!positive && !unsent) || state.PendingApproval.CallID != a.CallID) {
		return false
	}
	matches := 0
	for _, call := range state.PendingCalls {
		if call.ID == a.CallID {
			if !a.matches(call) {
				return false
			}
			matches++
		}
	}
	if entry := state.toolReturn(a.CallID); entry != nil && (entry.Outcome != nil || a.CallID != state.ToolDispatchID) {
		return false
	}
	return matches == 1
}

func (s *runState) clearToolAdmission(callID string) {
	if s.ToolAdmission != nil && s.ToolAdmission.CallID == callID {
		s.ToolAdmission = nil
	}
}

// A returned Call leaves the active physical slot exactly once, regardless
// of whether its durable outcome is consumed, staged or deferred.
func (s *runState) clearToolDispatch(callID string) {
	s.ToolDispatchID = ""
	s.clearToolAdmission(callID)
}

func newPendingToolApproval(checkpoint *kernel.Checkpoint, call tools.Call) (*pendingToolApproval, error) {
	if checkpoint == nil || strings.TrimSpace(checkpoint.ID) == "" ||
		strings.TrimSpace(call.ID) == "" || strings.TrimSpace(call.ToolKey) == "" ||
		!json.Valid(checkpoint.Payload) || !json.Valid(call.Arguments) {
		return nil, ErrApprovalRequired
	}
	digest, err := toolApprovalArgumentsDigest(call.Arguments)
	if err != nil {
		return nil, err
	}
	return &pendingToolApproval{
		CheckpointID: checkpoint.ID, CallID: call.ID, ToolKey: call.ToolKey,
		ArgumentsDigest: digest, PayloadDigest: approvalHash(checkpoint.Payload),
	}, nil
}

func approvalHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func toolApprovalArgumentsDigest(arguments json.RawMessage) (string, error) {
	// json.Marshal normalizes RawMessage formatting without changing its value.
	canonical, err := json.Marshal(arguments)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrApprovalRequired, err)
	}
	return approvalHash(canonical), nil
}

func (binding *pendingToolApproval) matches(checkpoint *kernel.Checkpoint, call tools.Call) bool {
	if binding == nil || checkpoint == nil || checkpoint.ID != binding.CheckpointID ||
		binding.CallID != call.ID || binding.ToolKey != call.ToolKey ||
		approvalHash(checkpoint.Payload) != binding.PayloadDigest {
		return false
	}
	digest, err := toolApprovalArgumentsDigest(call.Arguments)
	return err == nil && digest == binding.ArgumentsDigest
}

// approvalForPendingCall requires the exact committed Tool/call/checkpoint
// binding. A checkpoint without this persisted evidence cannot authorize a
// Tool after restart, even when a legacy payload happens to match.
func approvalForPendingCall(snapshot kernel.Snapshot, state runState) (*pendingToolApproval, bool) {
	call, ok := nextPendingCall(state)
	if !ok || snapshot.Checkpoint == nil || state.PendingApproval == nil {
		return nil, false
	}
	return state.PendingApproval, state.PendingApproval.matches(snapshot.Checkpoint, call)
}

func approvalDecision(checkpoint *kernel.Checkpoint) (plugin.ApprovalDecision, bool) {
	if checkpoint == nil || checkpoint.Status != kernel.CheckpointResolved || !json.Valid(checkpoint.Response) {
		return "", false
	}
	var response plugin.ApprovalResponse
	if err := json.Unmarshal(checkpoint.Response, &response); err != nil ||
		(response.Decision != plugin.ApprovalApprove && response.Decision != plugin.ApprovalReject) {
		return "", false
	}
	return response.Decision, true
}

func approvedPendingCall(snapshot kernel.Snapshot, state runState) bool {
	if _, ok := approvalForPendingCall(snapshot, state); !ok {
		return false
	}
	decision, ok := approvalDecision(snapshot.Checkpoint)
	return ok && decision == plugin.ApprovalApprove
}

func validResolvedApproval(before, resolved *kernel.Checkpoint, decision plugin.ApprovalDecision) bool {
	if before == nil || resolved == nil || before.ID != resolved.ID ||
		before.Kind != resolved.Kind || before.Status != kernel.CheckpointPending ||
		approvalHash(before.Payload) != approvalHash(resolved.Payload) {
		return false
	}
	got, ok := approvalDecision(resolved)
	return ok && got == decision
}
