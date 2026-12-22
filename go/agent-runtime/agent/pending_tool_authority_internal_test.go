package agent

import (
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

func TestPendingCatalogIsIndependentOfOutputCeiling(t *testing.T) {
	call := tools.Call{ID: "c1", ToolKey: "local.sample", Name: "sample"}
	def := tools.Definition{Key: call.ToolKey, Name: call.Name}
	fp, err := definitionFingerprint(def)
	if err != nil {
		t.Fatal(err)
	}
	for _, ceiling := range []int64{0, 128} {
		state := runState{MaxModelOutputTokens: ceiling}
		if !validPendingToolCatalog(state) {
			t.Fatalf("no pending calls require no proof: %d", ceiling)
		}
		state.PendingCalls = []tools.Call{call}
		if validPendingToolCatalog(state) || !errors.Is(validatePendingToolDefinition(state, call, def), ErrToolDiscoveryDenied) {
			t.Fatalf("missing proof at ceiling %d", ceiling)
		}
		state.PendingToolCatalog = map[string]string{call.ID: fp}
		if !validPendingToolCatalog(state) || validatePendingToolDefinition(state, call, def) != nil {
			t.Fatalf("matching proof rejected at ceiling %d", ceiling)
		}
		changed := def
		changed.Description = "different definition"
		if !errors.Is(validatePendingToolDefinition(state, call, changed), ErrToolDiscoveryDenied) {
			t.Fatalf("accepted changed definition at ceiling %d", ceiling)
		}
		state.PendingCalls = append(state.PendingCalls, tools.Call{ID: "other", ToolKey: call.ToolKey, Name: call.Name})
		if validPendingToolCatalog(state) {
			t.Fatalf("partial batch coverage at ceiling %d", ceiling)
		}
	}
}
