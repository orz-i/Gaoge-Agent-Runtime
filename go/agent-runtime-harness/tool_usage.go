package harness

import "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"

// ToolUsage is a read-only host projection of settled Turn ledger receipts.
// It includes descendants, excludes reservations and is independent of model prose.
// Hosted keys remain opaque: the host decides which tools are searches.
type ToolUsage struct {
	LocalCalls       int
	HostedCalls      int
	HostedCallsByKey map[string]int
	Incomplete       bool
}

func toolUsageFromLedger(ledger budget.Ledger) *ToolUsage {
	result := &ToolUsage{HostedCallsByKey: map[string]int{}}
	identified := 0
	for _, reservation := range ledger.Reservations {
		if reservation.Status == budget.ReservationHeld || reservation.Status == budget.ReservationWaiting {
			result.Incomplete = true
		}
		if reservation.Status != budget.ReservationSettled {
			continue
		}
		if key, ok := budget.SettledHostedToolKey(reservation); ok {
			result.HostedCallsByKey[key]++
			identified++
		}
		if reservation.Usage.LLMCalls == 0 {
			result.LocalCalls += reservation.Usage.ToolCalls
			continue
		}
		result.HostedCalls += reservation.Usage.HostedToolCalls
	}
	result.Incomplete = result.Incomplete || identified != result.HostedCalls
	return result
}
