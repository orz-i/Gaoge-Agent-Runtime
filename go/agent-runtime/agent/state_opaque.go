package agent

import (
	"context"
	"encoding/json"
	"errors"

	runtimebudget "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel/statehistory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// An absent output ceiling must stay absent when verifying a stop target's
// original seal. Native admission and decodeState require a positive ceiling.
type runState struct {
	ExternalToolCancellation *externalToolCancellation `json:"externalToolCancellation,omitempty"`

	ToolReturns          []returnedTool             `json:"toolReturns,omitempty"`
	OriginFingerprint    string                     `json:"originFingerprint,omitempty"`
	Messages             []model.Message            `json:"messages"`
	Model                string                     `json:"model,omitempty"`
	ModelOptions         json.RawMessage            `json:"modelOptions,omitempty"`
	OutputContract       *model.OutputContract      `json:"outputContract,omitempty"`
	MaxModelOutputTokens int64                      `json:"maxModelOutputTokens,omitempty"`
	WorkingStateSummary  *WorkingStateSummaryPolicy `json:"workingStateSummary,omitempty"`
	ToolKeys             []string                   `json:"toolKeys"`
	RequiredToolKeys     []string                   `json:"requiredToolKeys,omitempty"`
	HostedToolGrants     []HostedToolGrant          `json:"hostedToolGrants,omitempty"`
	Discovery            *discoveryState            `json:"discovery,omitempty"`
	BlockedToolKeys      []string                   `json:"blockedToolKeys,omitempty"`
	RequireToolCall      bool                       `json:"requireToolCall,omitempty"`
	CompletionRepair     bool                       `json:"completionRepair,omitempty"`
	Budget               runtimebudget.Snapshot     `json:"budget"`
	CallAllowance        *callAllowanceState        `json:"callAllowance,omitempty"`
	PendingCalls         []tools.Call               `json:"pendingCalls,omitempty"`
	PendingToolCatalog   map[string]string          `json:"pendingToolCatalog,omitempty"`
	PendingApproval      *pendingToolApproval       `json:"pendingApproval,omitempty"`
	ToolAdmission        *toolAdmission             `json:"toolAdmission,omitempty"`
	// A fenced Agent Run commits its Tool dispatch ID before invoking
	// external effects. A missing receipt requires explicit reconciliation.
	ToolDispatchID   string                     `json:"toolDispatchID,omitempty"`
	ToolRequeues     map[string]uint64          `json:"toolRequeues,omitempty"`
	ExternalSignals  []ExternalToolResultSignal `json:"externalSignals,omitempty"`
	ModelInvocations []ModelInvocation          `json:"modelInvocations,omitempty"`

	ToolProgressPolicy   *ToolProgressPolicy `json:"toolProgressPolicy,omitempty"`
	InputBinding         string              `json:"inputBinding,omitempty"`
	InputCursor          uint64              `json:"inputCursor,omitempty"`
	PauseRequest         *PauseRequest       `json:"pauseRequest,omitempty"`
	PausedReason         string              `json:"pausedReason,omitempty"`
	PendingSteering      []SteeringRecord    `json:"pendingSteering,omitempty"`
	AppliedSteeringCount uint64              `json:"appliedSteeringCount,omitempty"`
}

func (runner *Runner) loadState(ctx context.Context, runID string) (kernel.Snapshot, runState, error) {
	snapshot, err := runner.runtime.Load(ctx, runID)
	if err != nil {
		return kernel.Snapshot{}, runState{}, err
	}
	if snapshot.Run.Kind != RunKind || snapshot.Run.ParentRunID != "" {
		return snapshot, runState{}, ErrInvalidRequest
	}
	state, err := decodeState(snapshot.State)
	if kernel.RunParentID(snapshot.Run) != "" && (state.InputBinding != "" || state.WorkingStateSummary != nil) {
		return snapshot, runState{}, ErrInvalidRequest
	}
	return snapshot, state, err
}

func cloneRawJSON(value json.RawMessage) json.RawMessage {
	return append(json.RawMessage(nil), value...)
}

func encodeState(state runState) (json.RawMessage, error) {
	return encodeOriginalRunState(state)
}

func decodeState(encoded json.RawMessage) (runState, error) {
	state, err := decodeOriginalRunState(encoded)
	if err != nil {
		return runState{}, errors.Join(ErrInvalidRequest, err)
	}
	if !validFrozenToolProgressPolicy(state) {
		return runState{}, ErrInvalidRequest
	}
	if state.InputBinding == "" && state.InputCursor != 0 || state.InputBinding != "" && !validInputBinding(state.InputBinding) {
		return runState{}, ErrInvalidRequest
	}
	if state.OriginFingerprint != "" && !validFrozenOriginFingerprint(state.OriginFingerprint) {
		return runState{}, ErrInvalidRequest
	}
	if ValidateWorkingStateSummaryPolicy(state.WorkingStateSummary) != nil || !validContextSummaryState(state) ||
		state.MaxModelOutputTokens <= 0 || !modelInvocationsMatchOutputCeiling(state.ModelInvocations, state.MaxModelOutputTokens) ||
		state.Budget.Limits.MaxLLMCalls <= 0 || state.Budget.Limits.MaxToolCalls <= 0 ||
		!validAgentLimits(state.Budget.Limits) || !validAgentUsage(state.Budget.Usage) ||
		!validCallAllowance(state.CallAllowance, state.Budget.Limits) ||
		!toolKeysContainAll(state.ToolKeys, state.RequiredToolKeys) ||
		!validHostedGrantSnapshot(state.HostedToolGrants, state.ToolKeys) ||
		!validDiscoveryState(state) ||
		model.ValidateOutputContract(state.OutputContract) != nil ||
		!validToolReturns(state) ||
		!validToolAdmission(state) ||
		!validPendingToolCatalog(state) ||
		!validModelInvocations(state.ModelInvocations) ||
		!validPauseAndSteeringState(state) {
		return runState{}, ErrInvalidRequest
	}
	return state, nil
}

// The current seal preserves missing RawMessage values at required JSON
// positions. Model identity and receipts share the same lossless codec.
const originalStateEvidenceVersion = statehistory.AgentEvidenceVersion

type originalStateEvidence = jsoncontract.OpaqueEvidence
type originalStateRawField = jsoncontract.OpaqueField
type persistedRunState struct {
	runState
	OriginalStateEvidence *originalStateEvidence `json:"_originalStateEvidence"`
}

func encodeOriginalRunState(state runState) (json.RawMessage, error) {
	seal, err := jsoncontract.SealOpaque(originalStateEvidenceVersion, state)
	if err != nil {
		return nil, errors.Join(ErrInvalidRequest, err)
	}
	encoded, err := json.Marshal(persistedRunState{runState: state, OriginalStateEvidence: &seal})
	if err != nil {
		return nil, errors.Join(ErrInvalidRequest, err)
	}
	return encoded, nil
}
func decodeOriginalRunState(encoded json.RawMessage) (runState, error) {
	var saved persistedRunState
	if err := json.Unmarshal(encoded, &saved); err != nil {
		return runState{}, errors.Join(ErrInvalidRequest, err)
	}
	if err := jsoncontract.RestoreOpaque(originalStateEvidenceVersion, &saved.runState, saved.OriginalStateEvidence); err != nil {
		return runState{}, errors.Join(ErrInvalidRequest, err)
	}
	return saved.runState, nil
}
