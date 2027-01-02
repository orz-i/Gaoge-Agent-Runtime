package kernelstore

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// The outbox must preserve Wakeup, which the public event journal omits.
// Keep field order tied to EventDraft at compile time, with storage JSON tags.
type persistedEvent struct {
	Type             string          `json:"type"`
	Message          string          `json:"message,omitempty"`
	Data             json.RawMessage `json:"data,omitempty"`
	Wakeup           bool            `json:"wakeup,omitempty"`
	WakeupAt         *time.Time      `json:"wakeupAt,omitempty"`
	WakeupGeneration uint64          `json:"wakeupGeneration,omitempty"`
}

func EncodeTransition(drafts []kernel.EventDraft) ([]byte, error) {
	values := make([]persistedEvent, len(drafts))
	for i, draft := range drafts {
		values[i] = persistedEvent(draft)
	}
	return json.Marshal(values)
}

func DecodeTransition(raw []byte) ([]kernel.EventDraft, error) {
	var values []persistedEvent
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	events := make([]kernel.EventDraft, len(values))
	for i, event := range values {
		events[i] = kernel.EventDraft(event)
	}
	return events, nil
}

func TransitionID(runID string, revision uint64) string {
	return runID + ":" + strconv.FormatUint(revision, 10)
}

func ValidProjection(workID, runID string, revision uint64, status kernel.RunStatus, events []kernel.EventDraft) bool {
	return revision > 0 && workID == TransitionID(runID, revision) &&
		kernel.NeedsTransitionProjection(status, events)
}

func ValidTransitionLease(request kernel.TransitionLeaseRequest) bool {
	return strings.TrimSpace(request.TransitionID) != "" &&
		strings.TrimSpace(request.LeaseID) != "" && strings.TrimSpace(request.WorkerID) != ""
}

func ValidClaim(r kernel.TransitionClaimRequest) bool {
	return strings.TrimSpace(r.WorkerID) != "" && r.Limit > 0 && r.LeaseDuration > 0 && !r.Now.IsZero()
}

func ValidRetry(r kernel.TransitionRetryRequest) bool {
	return ValidTransitionLease(r.TransitionLeaseRequest) && !r.AvailableAt.IsZero()
}
