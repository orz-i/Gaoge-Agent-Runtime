package agent

import (
	"errors"
	"slices"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

const toolRetryExhausted = "agent.tool_retry_exhausted"

// toolOutcomeReceipt is the immutable terminal result in the original Effect.
type toolOutcomeReceipt struct {
	Result          tools.ExecutionResult `json:"result"`
	ErrorCode       string                `json:"errorCode,omitempty"`
	ErrorMessage    string                `json:"errorMessage,omitempty"`
	BlockedTools    []string              `json:"blockedTools,omitempty"`
	AllowCompletion bool                  `json:"allowCompletion,omitempty"`
}

func newToolOutcomeReceipt(result tools.ExecutionResult, err error) toolOutcomeReceipt {
	if tools.ValidRetryableNoEffectReceipt(result, err, result.Receipt.ExecutionID) {
		return toolOutcomeReceipt{Result: tools.CloneExecutionResult(result), ErrorCode: toolRetryExhausted, ErrorMessage: err.Error()}
	}
	code, message, _ := tools.RecoverableCallErrorInfo(err)
	return toolOutcomeReceipt{Result: tools.CloneExecutionResult(result),
		ErrorCode: code, ErrorMessage: message,
		BlockedTools: tools.RecoverableCallErrorBlockedToolKeys(err), AllowCompletion: tools.RecoverableCallErrorAllowsCompletion(err)}
}

// terminalError distinguishes an exact original refusal from invalid evidence.
// The second error never reaches the model as a recoverable Tool error.
func (r toolOutcomeReceipt) terminalError(id string) (error, error) {
	var refusal error
	if r.ErrorCode == toolRetryExhausted {
		refusal = tools.NewRetryableExecutionError(errors.New(r.ErrorMessage))
		if len(r.BlockedTools) != 0 || r.AllowCompletion || !tools.ValidRetryableNoEffectReceipt(r.Result, refusal, id) {
			return nil, ErrToolReceiptMismatch
		}
	} else if r.ErrorCode != "" {
		refusal = tools.NewRecoverableCallErrorWithBlockedTools(r.ErrorCode, r.ErrorMessage, nil, r.BlockedTools...)
		var typed *tools.RecoverableCallError
		if !errors.As(refusal, &typed) || typed.Code != r.ErrorCode || typed.Message != r.ErrorMessage ||
			!slices.Equal(typed.BlockedToolKeys, r.BlockedTools) {
			return nil, ErrToolReceiptMismatch
		}
		typed.AllowCompletion = r.AllowCompletion
	} else if r.ErrorMessage != "" || len(r.BlockedTools) != 0 || r.AllowCompletion {
		return nil, ErrToolReceiptMismatch
	}
	if terminal, _ := qualifyToolReturn(r.Result, refusal, id); !terminal {
		return nil, ErrToolReceiptMismatch
	}
	return refusal, nil
}
