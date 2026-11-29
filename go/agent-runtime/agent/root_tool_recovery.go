package agent

import (
	"reflect"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// One returned frontier references the immutable pending Calls. A wait becomes
// a terminal receipt in place; neither recovery nor batch joining copies Calls.
type returnedTool struct {
	CallID         string              `json:"callID"`
	Wait           *PendingTool        `json:"wait,omitempty"`
	Outcome        *toolOutcomeReceipt `json:"outcome,omitempty"`
	ApprovalDigest string              `json:"approvalDigest,omitempty"`
}

func (s *runState) stageToolReceipt(call tools.Call, outcome toolOutcomeReceipt, approval string) error {
	if s.ToolDispatchID != call.ID {
		return ErrToolReceiptMismatch
	}
	if _, err := outcome.terminalError(call.ID); err != nil {
		return err
	}
	if current, ok := nextPendingCall(*s); !ok || !sameRecoveredCall(current, call) {
		return ErrToolReceiptMismatch
	}
	entry := s.toolReturn(call.ID)
	if entry != nil && entry.Outcome != nil {
		return ErrToolReceiptMismatch
	}
	// Terminal facts retain receipt arrival order, independently of child
	// dispatch order. The business loop consumes them only after retirement.
	var wait *PendingTool
	if entry != nil {
		wait = clonePendingTool(entry.Wait)
	}
	s.removeToolReturn(call.ID)
	s.ToolReturns = append(s.ToolReturns, returnedTool{CallID: call.ID, Wait: wait, Outcome: &outcome, ApprovalDigest: approval})
	s.clearToolDispatch(call.ID)
	return nil
}

func sameRecoveredCall(a, b tools.Call) bool {
	return reflect.DeepEqual(a, b)
}
