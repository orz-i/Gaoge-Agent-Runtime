package kernelstore

import (
	"errors"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func TestPlanEffectsRejectsConsumedOrForeignIdentity(t *testing.T) {
	effect := kernel.Effect{ID: "old", RunID: "run", Kind: "model", Input: []byte("{}"), Phase: kernel.EffectPending}
	m := kernel.StoreMutation{Record: kernel.Record{Run: kernel.Run{ID: "run", Frontier: "old"}}, Effects: []kernel.EffectChange{{After: effect}}}
	effects := map[string]kernel.Effect{}
	err := PlanEffects(&m, kernel.CommitAuthority{}, effects, func(id string) (bool, error) { return id == "old", nil })
	if !errors.Is(err, kernel.ErrConflict) || len(effects) != 0 {
		t.Fatalf("identity reused: %+v %v", effects, err)
	}
}

func TestExecutionUsesStoredDeadline(t *testing.T) {
	now := time.Unix(123, 0)
	lease := kernel.ExecutionLease{RunID: "r", OwnerID: "owner", LeaseID: "token", Epoch: 2, ExpiresAt: now.Add(time.Hour)}
	stored := lease
	stored.ExpiresAt = now
	if err := CheckExecution(kernel.RunStatusRunning, stored, &lease, false, now); !errors.Is(err, kernel.ErrExecutionConflict) {
		t.Fatalf("expired lease accepted: %v", err)
	}
	if err := CheckExecution(kernel.RunStatusRunning, stored, &lease, false, now.Add(-time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err := CheckExecution(kernel.RunStatus("unknown"), kernel.ExecutionLease{}, nil, false, now); !errors.Is(err, kernel.ErrExecutionRequired) {
		t.Fatalf("unrecognized status accepted: %v", err)
	}
}
