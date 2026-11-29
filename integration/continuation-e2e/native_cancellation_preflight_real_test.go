package continuatione2e

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	postgresadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// A disconnect before native control must neither mutate the Run nor elect
// another Host authority. A fresh authorized request can cancel the same Run.
func TestRealPostgresNativeCancellationPreflightReadRecoveryAcrossConnections(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	for _, recovery := range []string{"same-connection", "new-connection"} {
		t.Run(recovery, func(t *testing.T) {
			db, isolated := managedRecoveryDatabase(t, dsn)
			if err := postgresadapter.Migrate(db); err != nil {
				t.Fatal(err)
			}
			if err := harnesspostgres.Migrate(db); err != nil {
				t.Fatal(err)
			}
			physical := &realCancelledRequestKernelStore{
				KernelStore: postgresadapter.NewKernelStore(db), readAt: 1,
			}
			first, hostStore, runtime := newRealCancelledRequestHost(t, db, physical)
			request := harness.StartRequest{
				HostThread:    harness.HostRef{Kind: "conversation", ID: "custom-cancel-preflight"},
				HostTurn:      harness.HostRef{Kind: "conversation_turn", ID: "custom-cancel-preflight"},
				Actor:         kernel.ActorRef{TenantID: "test", ActorID: "agent"},
				Thread:        kernel.ThreadRef{Kind: "conversation", ID: "custom-cancel-preflight"},
				Goal:          "pause then cancel without custom dispatch",
				Config:        harness.ConfigSnapshot{AgentSpec: harness.AgentSpec{Model: "fixture-control"}},
				CallAllowance: &agent.CallAllowance{LLMCalls: 1},
			}
			paused, err := first.StartAgentTurn(t.Context(), request)
			if err != nil || paused.Turn.Status != harness.TurnPausedBudget {
				t.Fatalf("could not create paused Agent: status=%s err=%v", paused.Turn.Status, err)
			}
			owner, ok := harness.TopLevelInvocation(paused)
			if !ok {
				t.Fatal("missing root Invocation")
			}
			native, err := agent.NewRunner(agent.Dependencies{
				Runtime: runtime, Model: realControlResponseModel{},
				CompletionPolicies: []agent.CompletionPolicy{&realControlPauseOnce{}},
				Limits:             agent.Limits{MaxLLMCalls: 4, MaxToolCalls: 2},
			})
			if err != nil {
				t.Fatal(err)
			}
			nativeHost, err := harness.NewRunner(harness.Dependencies{
				Runtime: runtime, Agent: native, Store: hostStore,
				Clock: managedRecoveryClock{},
			})
			if err != nil {
				t.Fatal(err)
			}
			disconnected, abort := context.WithCancel(t.Context())
			defer abort()
			physical.cancel = abort
			physical.armed.Store(true)
			_, firstErr := nativeHost.Cancel(disconnected, paused.Turn.ID, "disconnected before control")
			physical.armed.Store(false)
			if !errors.Is(firstErr, context.Canceled) ||
				physical.controlCalls.Load() != 0 || physical.reads.Load() < 1 {
				t.Fatalf("first request failed the pre-control boundary: err=%v physicalCAS=%d reads=%d",
					firstErr, physical.controlCalls.Load(), physical.reads.Load())
			}
			recovered, err := runtime.Load(t.Context(), owner.ExecutionRefID)
			if err != nil || recovered.Run.Status != kernel.RunStatusPausedBudget {
				t.Fatalf("first disconnected request changed Kernel: status=%s err=%v", recovered.Run.Status, err)
			}
			second := nativeHost
			secondStore := hostStore
			secondRuntime := runtime
			if recovery == "new-connection" {
				db2 := openManagedRecoveryDB(t, isolated)
				second, secondStore, secondRuntime = newRealControlHost(t, db2, nil)
			}
			items, err := secondStore.ListItems(t.Context(), paused.Turn.ID, 0, 500)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range items {
				if item.ParentItemID == harness.CancellationFenceParentItemID &&
					item.Kind == harness.ItemDiagnostic && item.Status == harness.ItemStarted {
					t.Fatal("native preflight elected Host cancellation authority")
				}
			}
			if harness.ActiveCancellationFence(items) {
				t.Fatal("proven pre-custom read failure stranded SQL cancellation intent")
			}
			cancelled, err := second.Cancel(t.Context(), paused.Turn.ID, "fresh authorized cancellation")
			if err != nil || cancelled.Turn.Status != harness.TurnCancelled {
				t.Fatalf("new cancellation blocked: status=%s err=%v", cancelled.Turn.Status, err)
			}
			final, err := secondRuntime.Load(t.Context(), owner.ExecutionRefID)
			if err != nil || final.Run.Status != kernel.RunStatusCancelled {
				t.Fatalf("authoritative Kernel Run not cancelled: status=%s err=%v", final.Run.Status, err)
			}
			expectedNativeCalls := int32(0)
			if recovery == "same-connection" {
				expectedNativeCalls = 1
			}
			if physical.controlCalls.Load() != expectedNativeCalls {
				t.Fatalf("unexpected native Commit calls: got=%d want=%d",
					physical.controlCalls.Load(), expectedNativeCalls)
			}
		})
	}
}
