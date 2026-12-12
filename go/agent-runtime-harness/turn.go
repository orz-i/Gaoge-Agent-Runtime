package harness

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// TurnStatus is the durable Harness execution status.
type TurnStatus string

const (
	TurnAccepted     TurnStatus = "accepted"
	TurnRunning      TurnStatus = "running"
	TurnWaitingInput TurnStatus = "waiting_input"
	TurnPausedBudget TurnStatus = "paused_budget"
	TurnPausedUser   TurnStatus = "paused_user"
	TurnCompleted    TurnStatus = "completed"
	TurnFailed       TurnStatus = "failed"
	TurnCancelled    TurnStatus = "cancelled"
)

// Turn is the durable root of one Harness execution tree. Child execution
// identities live in Agent Invocations rather than on the Turn itself.
type Turn struct {
	ID                  string               `json:"id"`
	SessionID           string               `json:"sessionID"`
	HostTurn            HostRef              `json:"hostTurn"`
	ConfigSnapshotID    string               `json:"configSnapshotID"`
	ContextCheckpointID string               `json:"contextCheckpointID,omitempty"`
	ContextRef          ContextCheckpointRef `json:"contextRef,omitempty"`
	Status              TurnStatus           `json:"status"`
	Revision            uint64               `json:"revision"`
	ErrorCode           string               `json:"errorCode,omitempty"`
	ErrorDetail         string               `json:"errorDetail,omitempty"`
	CreatedAt           time.Time            `json:"createdAt"`
	UpdatedAt           time.Time            `json:"updatedAt"`
}

// Output is the provider-neutral terminal result projection returned by Harness.
type Output struct {
	ContentType string          `json:"contentType"`
	Content     json.RawMessage `json:"content"`
}

// Snapshot is a complete durable Harness Turn projection plus the current root output if available.
type Snapshot struct {
	Session      Session            `json:"session"`
	Turn         Turn               `json:"turn"`
	Config       ConfigSnapshot     `json:"config"`
	Invocations  []Invocation       `json:"invocations"`
	Interactions []Interaction      `json:"interactions"`
	Items        []Item             `json:"items"`
	Output       *Output            `json:"output,omitempty"`
	Budget       *budget.LedgerView `json:"budget,omitempty"`
	// ToolUsage is derived host presentation metadata, not a new wire contract.
	ToolUsage *ToolUsage `json:"-"`
	Subtasks  []Subtask  `json:"subtasks,omitempty"`
}

// TurnID deterministically derives one Harness Turn identity within a Session.
func TurnID(sessionID string, hostTurn HostRef) (string, error) {
	sessionID = strings.TrimSpace(sessionID)
	normalized, err := normalizeHostRef(hostTurn)
	if err != nil || sessionID == "" {
		return "", ErrInvalidRequest
	}
	return stableID("ht", sessionID, normalized.Kind, normalized.ID), nil
}

func turnStatusFromRuntime(status kernel.RunStatus) (TurnStatus, error) {
	switch status {
	case kernel.RunStatusRunning:
		return TurnRunning, nil
	case kernel.RunStatusWaitingInput:
		return TurnWaitingInput, nil
	case kernel.RunStatusPausedBudget:
		return TurnPausedBudget, nil
	case kernel.RunStatusPausedUser:
		return TurnPausedUser, nil
	case kernel.RunStatusCompleted:
		return TurnCompleted, nil
	case kernel.RunStatusFailed:
		return TurnFailed, nil
	case kernel.RunStatusCancelled:
		return TurnCancelled, nil
	default:
		return "", ErrInvalidRequest
	}
}

func terminalTurnStatus(status TurnStatus) bool {
	return status == TurnCompleted || status == TurnFailed || status == TurnCancelled
}

func cloneOutput(value *Output) *Output {
	if value == nil {
		return nil
	}
	result := *value
	result.Content = append(json.RawMessage(nil), value.Content...)
	return &result
}
