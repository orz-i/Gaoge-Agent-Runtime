package kernelstore

import (
	"crypto/rand"
	"encoding/hex"
	"math"
	"strings"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func LeaseID() (string, error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(token[:]), nil
}

func ValidDuration(ttl time.Duration) bool {
	return ttl >= time.Millisecond && ttl <= 24*time.Hour
}

func ValidExecutionLease(l kernel.ExecutionLease) bool {
	return strings.TrimSpace(l.RunID) != "" && strings.TrimSpace(l.OwnerID) != "" && strings.TrimSpace(l.LeaseID) != "" &&
		l.Epoch > 0 && l.Epoch <= math.MaxInt64 && !l.ExpiresAt.IsZero()
}

func ValidQuarantine(value kernel.ExecutionQuarantine) bool {
	return value.RunID != "" && strings.TrimSpace(value.RunID) == value.RunID &&
		value.Revision > 0 && value.Revision <= math.MaxInt64 &&
		value.Generation <= math.MaxInt64 &&
		value.Reason != "" && len(value.Reason) <= 64 &&
		strings.TrimSpace(value.Reason) == value.Reason
}

// LeaseMatches compares the actual stored expiry with engine time.
// The caller's expiry is informational and can be stale after renewal.
func LeaseMatches(stored, lease kernel.ExecutionLease, now time.Time) bool {
	return stored.RunID == lease.RunID && stored.Epoch > 0 && stored.Epoch == lease.Epoch &&
		stored.OwnerID == lease.OwnerID && stored.LeaseID == lease.LeaseID && now.Before(stored.ExpiresAt)
}

func CheckExecution(status kernel.RunStatus, stored kernel.ExecutionLease, lease *kernel.ExecutionLease, quarantined bool, now time.Time) error {
	switch status {
	case kernel.RunStatusCompleted, kernel.RunStatusFailed, kernel.RunStatusCancelled:
		return kernel.ErrTerminal
	case kernel.RunStatusRunning, kernel.RunStatusWaitingInput, kernel.RunStatusPausedBudget, kernel.RunStatusPausedUser:
	default:
		return kernel.ErrExecutionRequired
	}
	if quarantined {
		return kernel.ErrExecutionQuarantined
	}
	if lease == nil {
		if stored.Epoch > 0 {
			return kernel.ErrExecutionRequired
		}
		return nil
	}
	if !ValidExecutionLease(*lease) || lease.RunID != stored.RunID {
		return kernel.ErrExecutionConflict
	}
	if status != kernel.RunStatusRunning {
		return kernel.ErrExecutionRequired
	}
	if !LeaseMatches(stored, *lease, now) {
		return kernel.ErrExecutionConflict
	}
	return nil
}
