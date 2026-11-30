package harness

import (
	"encoding/hex"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
)

// historicalRootForRun consumes the same immutable transition chain as frozen
// children, without inventing the first Attempt's actual execution reference.
func historicalRootForRun(root Invocation, runID string, items []Item, ledger *budget.Ledger) (Invocation, bool) {
	if runID == root.ExecutionRefID {
		return root, true
	}
	for attempt := root.Attempt - 1; attempt > 0; attempt-- {
		binding := childRootBinding{InvocationID: root.ID, ExecutionRefID: runID, Attempt: attempt}
		if historicalRetryRootBound(root, binding, ledger, items) {
			original := root
			original.Attempt, original.ExecutionRefID = attempt, runID
			return original, true
		}
	}
	return Invocation{}, false
}

func matchesDelegationPayload(p delegationItemPayload, d handoff.Delegation, parent string) bool {
	return p.DelegationID == d.ID && p.ChildRunID == d.ChildRunID && p.ParentRunID == parent &&
		p.MemberID == d.MemberID && p.MemberRevision == d.MemberRevision && p.Goal == d.Goal &&
		(p.Execution == nil || sameHandoffFrozenExecution(d, *p.Execution))
}

func frozenDelegationAdmissionPayload(root Invocation, item Item) (delegationItemPayload, bool) {
	var payload delegationItemPayload
	if (item.Status != ItemWaiting && item.Status != ItemStarted) ||
		item.Kind != ItemDelegation || item.TurnID != root.TurnID || item.Seq == 0 || item.ParentItemID != "" ||
		!decodeTypedAuthorityJSON(item.Payload, &payload) || payload.Execution == nil ||
		payload.DelegationID == "" || payload.ParentRunID == "" || payload.MemberID == "" || payload.Goal == "" ||
		payload.Status != handoff.StatusQueued || len(payload.Result) != 0 {
		return payload, false
	}
	frozen := *payload.Execution
	if !matchesDelegationPayload(payload, frozen, payload.ParentRunID) || frozen.ChildRunID != item.RunID || frozen.Status != handoff.StatusQueued ||
		len(frozen.Result) != 0 || frozen.Error != "" || frozen.ErrorCode != "" ||
		item.ID != stableID("hid", root.TurnID, frozen.ID, string(item.Status)) {
		return payload, false
	}
	// Manual waits intentionally have no model Call hash. A present hash must
	// still be complete; neither kind is a physical dispatch capability.
	if payload.OriginalCallHash != "" {
		if item.Status != ItemWaiting || len(payload.OriginalCallHash) != 64 {
			return payload, false
		}
		if _, err := hex.DecodeString(payload.OriginalCallHash); err != nil {
			return payload, false
		}
	}
	return payload, true
}
