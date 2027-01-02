package harness_test

import (
	"errors"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
)

func TestModelOutputCeilingRequiredAndSealed(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	if _, err := harness.SealConfigSnapshot("output-limit-turn", harness.ConfigSnapshot{AgentSpec: harness.AgentSpec{Model: "fixture"}}, now); !errors.Is(err, harness.ErrInvalidRequest) {
		t.Fatalf("missing output ceiling accepted: %v", err)
	}
	limited, err := harness.SealConfigSnapshot("output-limit-turn", harness.ConfigSnapshot{AgentSpec: harness.AgentSpec{Model: "fixture", MaxModelOutputTokens: 256}}, now)
	if err != nil || limited.ID == "" || limited.ContentHash == "" || limited.MaxModelOutputTokens != 256 {
		t.Fatalf("output ceiling is not frozen into config: %+v err=%v", limited, err)
	}
	changed, err := harness.SealConfigSnapshot("output-limit-turn", harness.ConfigSnapshot{AgentSpec: harness.AgentSpec{Model: "fixture", MaxModelOutputTokens: 257}}, now)
	if err != nil || changed.ID == limited.ID {
		t.Fatalf("different ceiling reused config identity: %+v err=%v", changed, err)
	}
	if _, err = harness.SealConfigSnapshot("output-limit-turn", harness.ConfigSnapshot{AgentSpec: harness.AgentSpec{MaxModelOutputTokens: -1}}, now); !errors.Is(err, harness.ErrInvalidRequest) {
		t.Fatalf("negative output ceiling accepted: %v", err)
	}
}
