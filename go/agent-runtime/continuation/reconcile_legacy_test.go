package continuation_test

import (
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/continuation"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	queuecore "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/queue"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

// Hosts must provide bounded relation discovery for durable recovery.
type legacyRelationStore struct{ runrelation.Store }

func TestSchedulerRejectsRelationStoreWithoutBoundedRecovery(t *testing.T) {
	store := memory.NewStore()
	runtime := newRuntimeWithStore(t, store)
	registry, err := runrelation.New(legacyRelationStore{Store: memory.NewRunRelationStore()}, fixedClock{})
	if err != nil {
		t.Fatal(err)
	}
	queue := queuecore.NewMemory(queuecore.Dependencies{Clock: fixedClock{}})
	if _, err := continuation.NewScheduler(continuation.SchedulerDependencies{Outbox: store, Queue: queue, Relations: registry, Runs: runtime}); !errors.Is(err, continuation.ErrInvalidInput) {
		t.Fatalf("scheduler accepted unbounded reconciliation: %v", err)
	}
}
