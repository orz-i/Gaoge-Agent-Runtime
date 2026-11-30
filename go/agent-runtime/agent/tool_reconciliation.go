package agent

import (
	"context"
	"errors"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// ToolOutcomeVerifier is a trusted host/provider lookup, NOT an executor.
// It must verify the durable external disposition for the exact RunID/CallID
// using a provider-owned idempotency record or receipt. It must never
// dispatch/retry the Tool, write its shared Budget settlement, or derive
// "committed" from untrusted user input. Native Runtime owns settlement.
// Register it with the Runner at construction; no arbitrary result supplied
// to ReconcileToolOutcome can bypass this provider verification.
type ToolOutcomeVerifier interface {
	VerifyCommittedTool(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error)
}

// ToolOutcomeVerifierFunc adapts one trusted provider lookup function.
type ToolOutcomeVerifierFunc func(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error)

func (fn ToolOutcomeVerifierFunc) VerifyCommittedTool(ctx context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
	return fn(ctx, request)
}

// A provider lookup supplies a terminal committed result for exactly the
// requested Call. Both recovery and delegated custody use this qualification;
// the caller still owns the original Run, ledger and approval checks.
func validCommittedToolResult(result tools.ExecutionResult, callID string) bool {
	terminal, _ := qualifyToolReturn(result, nil, callID)
	return terminal && result.Receipt.Disposition == "committed"
}

func verifyCommittedTool(ctx context.Context, verifier ToolOutcomeVerifier, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
	result, err := verifier.VerifyCommittedTool(ctx, request)
	if err != nil {
		return tools.ExecutionResult{}, errors.Join(ErrToolOutcomeUnknown, err)
	}
	if !validCommittedToolResult(result, request.Call.ID) {
		return tools.ExecutionResult{}, ErrToolReceiptMismatch
	}
	return result, nil
}
