package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

func TestToolUsageUsesSettledReceiptsAcrossDescendants(t *testing.T) {
	ledger := budget.Ledger{Limits: budget.Limits{MaxHostedToolCalls: 4}, Reservations: map[string]budget.Reservation{}}
	for _, runID := range []string{"root", "child", "grandchild"} {
		ledger.Reservations["model:"+runID] = budget.Reservation{RunID: runID, Status: budget.ReservationSettled, Usage: budget.Usage{LLMCalls: 1, HostedToolCalls: 1, ToolCalls: 1}}
		for _, call := range []model.HostedToolCall{
			{ID: "search", ToolKey: "native.web_search", Status: "completed"},
			{ID: "pending", ToolKey: "native.web_search", Status: "in_progress"},
		} {
			receipt := hostedUsageFixture(runID, call)
			ledger.Reservations[receipt.ID] = receipt
		}
	}
	ledger.Reservations["local"] = budget.Reservation{Status: budget.ReservationSettled, Usage: budget.Usage{ToolCalls: 5}}
	ledger.Reservations["unsent"] = budget.Reservation{Status: budget.ReservationReleased, Requested: budget.Usage{HostedToolCalls: 1, ToolCalls: 1}}
	usage := toolUsageFromLedger(ledger)
	if usage.LocalCalls != 5 || usage.HostedCalls != 3 || usage.HostedCallsByKey["native.web_search"] != 3 || !usage.Incomplete {
		t.Fatalf("limits, child prose, duplicate events or unsent work affected actual counts: %+v", usage)
	}
	cloned := cloneSnapshot(Snapshot{ToolUsage: usage})
	cloned.ToolUsage.HostedCallsByKey["native.web_search"] = 99
	if usage.HostedCallsByKey["native.web_search"] != 3 {
		t.Fatal("snapshot usage map aliases original")
	}
	raw, err := json.Marshal(Snapshot{ToolUsage: usage})
	if err != nil || strings.Contains(string(raw), "HostedCalls") || strings.Contains(string(raw), "toolUsage") {
		t.Fatalf("host-only projection changed the HTTP contract: %s %v", raw, err)
	}
}

func TestToolUsageSeparatesNativeKindsAndIncompleteAccounting(t *testing.T) {
	image := hostedUsageFixture("root", model.HostedToolCall{ID: "image", ToolKey: "native.image_generation", Status: "completed"})
	ledger := budget.Ledger{Reservations: map[string]budget.Reservation{
		"model:image": {Status: budget.ReservationSettled, Usage: budget.Usage{LLMCalls: 1, ToolCalls: 1, HostedToolCalls: 1}},
		image.ID:      image,
	}}
	usage := toolUsageFromLedger(ledger)
	if usage.Incomplete || usage.HostedCallsByKey["native.web_search"] != 0 || usage.HostedCallsByKey["native.image_generation"] != 1 {
		t.Fatalf("non-search native call misclassified: %+v", usage)
	}
	for _, reservation := range []budget.Reservation{
		{Status: budget.ReservationHeld, Dispatched: true, Requested: budget.Usage{HostedToolCalls: 2}},
		{Status: budget.ReservationWaiting, Requested: budget.Usage{HostedToolCalls: 2}},
		{Status: budget.ReservationSettled, Usage: budget.Usage{LLMCalls: 1, HostedToolCalls: 1}, Receipt: json.RawMessage(`invalid`)},
		{Status: budget.ReservationSettled, Usage: budget.Usage{LLMCalls: 1, HostedToolCalls: 1}, Receipt: json.RawMessage(`{}`)},
	} {
		ledger.Reservations["unresolved"] = reservation
		if usage = toolUsageFromLedger(ledger); !usage.Incomplete || usage.HostedCallsByKey["native.web_search"] != 0 {
			t.Fatalf("unresolved work fabricated a search count: %+v", usage)
		}
	}
	image.Receipt = json.RawMessage(`{"id":"image","toolKey":"native.web_search","status":"completed"}`)
	ledger.Reservations[image.ID] = image
	if usage = toolUsageFromLedger(ledger); !usage.Incomplete || len(usage.HostedCallsByKey) != 0 {
		t.Fatalf("a forged Hosted key was counted: %+v", usage)
	}
}

func hostedUsageFixture(runID string, call model.HostedToolCall) budget.Reservation {
	identity, _ := json.Marshal([3]string{runID, call.ToolKey, call.ID})
	digest := sha256.Sum256(identity)
	hash := hex.EncodeToString(digest[:])
	status := budget.ReservationSettled
	if !model.HostedToolTerminalStatus(call.Status) {
		status = budget.ReservationHeld
	}
	receipt, _ := json.Marshal(call)
	return budget.Reservation{ID: "hosted:" + hash, RunID: runID, RequestHash: hash, Requested: budget.Usage{ToolCalls: 1, HostedToolCalls: 1}, Status: status, Dispatched: true, Receipt: receipt}
}
