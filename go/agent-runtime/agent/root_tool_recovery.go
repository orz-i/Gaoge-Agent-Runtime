package agent

import (
	"reflect"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// One returned frontier references an immutable pending Call. A nil Wait
// points to its recorded Effect, ready for the Agent reducer to consume.
type returnedTool struct {
	CallID string       `json:"callID"`
	Wait   *PendingTool `json:"wait,omitempty"`
}

func (s *runState) stageToolReceipt(call tools.Call) error {
	if s.ToolDispatchID != call.ID {
		return ErrToolReceiptMismatch
	}
	if current, ok := nextPendingCall(*s); !ok || !sameRecoveredCall(current, call) {
		return ErrToolReceiptMismatch
	}
	entry := s.toolReturn(call.ID)
	if entry != nil && entry.Wait == nil {
		return ErrToolReceiptMismatch
	}
	// Retain receipt arrival order, independently of child dispatch order.
	s.removeToolReturn(call.ID)
	s.ToolReturns = append(s.ToolReturns, returnedTool{CallID: call.ID})
	s.clearToolDispatch(call.ID)
	return nil
}

func sameRecoveredCall(a, b tools.Call) bool {
	return reflect.DeepEqual(a, b)
}
