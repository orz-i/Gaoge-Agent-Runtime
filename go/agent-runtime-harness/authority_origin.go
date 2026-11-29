package harness

import (
	"encoding/json"
	"strings"
)

// Old execution facts stay readable only by the original profile writer.
func IsRetiredAuthorityItem(item Item) bool {
	switch item.ParentItemID {
	case "harness.cancel.effect", "harness.cancel.fence", "harness.execution.dispatch", "harness.cancel.child.busy":
		return true
	}
	for _, prefix := range []string{"hcanceleffect_", "hcanceleffectdone_", "hcancel_", "hcancelclosed_", "hcancelchildbusy_", "hdispatch_", "hdispatchdone_", "hcontclaim_", "hcontdone_"} {
		if strings.HasPrefix(item.ID, prefix) || strings.HasPrefix(item.ParentItemID, prefix) {
			return true
		}
	}
	var payload struct{ Boundary string }
	_ = json.Unmarshal(item.Payload, &payload)
	return payload.Boundary == "managed_dispatch_transferred" || payload.Boundary == "managed_dispatch_cancelled_before_next_effect"
}
