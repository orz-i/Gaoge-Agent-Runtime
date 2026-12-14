package harnesspostgres_test

import (
	"errors"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres/conformance"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

func generationWithHost(store harness.Store) conformance.Fixture {
	k, r := memory.NewStore(), memory.NewRunRelationStore()
	return conformance.Fixture{Host: store, Kernel: k, Relations: r, Reopen: func() (kernel.Store, harness.Store, runrelation.Store) { return k, store, r }}
}

func postgresGeneration(t *testing.T) conformance.Fixture {
	return generationWithHost(newStore(t))
}

func TestRootGenerationLifecycle(t *testing.T) {
	conformance.Backend(func(*testing.T) conformance.Fixture { return generationWithHost(harness.NewMemoryStore()) }).Run(t)
}

func TestRealPostgresRootGenerationLifecycle(t *testing.T) {
	conformance.Backend(postgresGeneration).Run(t)
}

type generationClock struct{}

func (generationClock) Now() time.Time { return time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC) }

func TestPublicItemAppendCannotForgeAttemptTransition(t *testing.T) {
	for name, create := range rootInvocationStores() {
		t.Run(name, func(t *testing.T) {
			store := create(t)
			previous := rootInvocationFixture("transition-root", "transition-turn", "")
			previous.Status = harness.InvocationCancelled
			now := generationClock{}.Now()
			if _, _, err := store.CreateTurn(t.Context(), harness.Turn{ID: previous.TurnID, SessionID: "session", HostTurn: harness.HostRef{Kind: "test", ID: "source"}, ConfigSnapshotID: "legacy-config", Status: harness.TurnCancelled, Revision: 1, CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			fact, err := harness.RootRetryTransitionFact(previous, "new-root-run", generationClock{}.Now())
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err = store.AppendItem(t.Context(), fact); !errors.Is(err, harness.ErrConflict) {
				t.Fatalf("public Item minted Store-owned retry authority: %v", err)
			}
		})
	}
}
