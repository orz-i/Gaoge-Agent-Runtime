package agent

import "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"

// qualifyToolReturn classifies a returned original Call once. An omitted
// descriptor is a scheduled/opaque pending return; a retryable no-effect
// receipt can be observed but is not a consumable terminal business outcome.
func qualifyToolReturn(result tools.ExecutionResult, err error, id string) (terminal bool, pending string) {
	if result.Receipt.ExecutionID != id {
		return false, ""
	}
	if err != nil {
		return tools.ValidRecoverableNoEffectReceipt(result, err, id), ""
	}
	if tools.ValidateExecutionResult(result) != nil {
		return false, ""
	}
	if result.Receipt.Disposition != tools.ReceiptDispositionPending {
		return true, ""
	}
	if result.Pending == nil {
		return false, "pending"
	}
	return false, string(result.Pending.Kind)
}
