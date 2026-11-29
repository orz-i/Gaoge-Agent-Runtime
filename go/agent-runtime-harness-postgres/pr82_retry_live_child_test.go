package harnesspostgres_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness/conformance"
)

// A child product projection is insufficient authority to rotate its live root.
func TestPR82RetryRefusesUnresolvedNativeAndRemoteChildrenAcrossStores(t *testing.T) {
	for name, create := range rootInvocationStores() {
		t.Run(name, func(t *testing.T) {
			assertRetryChildExecutionFenceScenarios(t, create(t), "retry-live-"+name)
		})
	}
}

func TestRealPostgresPR82RetryRefusesUnresolvedNativeAndRemoteChildren(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, _ := openIsolatedHarnessPostgres(t, dsn)
	if err := harnesspostgres.Migrate(db); err != nil {
		t.Fatal(err)
	}
	store, err := harnesspostgres.New(db)
	if err != nil {
		t.Fatal(err)
	}
	assertRetryChildExecutionFenceScenarios(t, store, "real-postgres-retry-live")
}

func assertRetryChildExecutionFenceScenarios(t *testing.T, store harness.Store, prefix string) {
	t.Helper()
	scenarios := []struct {
		name   string
		status harness.InvocationStatus
		remote bool
	}{
		{"native-running", harness.InvocationRunning, false},
		{"native-waiting", harness.InvocationWaitingInput, false},
		{"native-paused", harness.InvocationPausedBudget, false},
		{"accepted-native", harness.InvocationAccepted, false},
		{"accepted-remote", harness.InvocationAccepted, true},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			turnID := prefix + "-" + scenario.name
			ctx := t.Context()
			now := time.Now().UTC()
			turn := harness.Turn{
				ID: turnID, SessionID: "session-" + turnID,
				HostTurn:         harness.HostRef{Kind: "turn", ID: turnID},
				ConfigSnapshotID: "config-" + turnID, Status: harness.TurnRunning,
				Revision: 1, CreatedAt: now, UpdatedAt: now,
			}
			if _, _, err := store.CreateTurn(ctx, turn); err != nil {
				t.Fatal(err)
			}
			input := json.RawMessage(`{"goal":"frozen"}`)
			sum := sha256.Sum256(input)
			hash := hex.EncodeToString(sum[:])
			root := harness.Invocation{
				ID: "root-" + turnID, TurnID: turnID, ExecutionRefID: "r1-" + turnID,
				Input: input, InputHash: hash, Status: harness.InvocationRunning,
				Attempt: 1, Revision: 1, OutputRefs: []harness.HostRef{}, CreatedAt: now, UpdatedAt: now,
			}
			if _, _, err := store.CreateInvocation(ctx, root); err != nil {
				t.Fatal(err)
			}
			child := harness.Invocation{
				ID: "child-" + turnID, TurnID: turnID, ParentItemID: "parent-item",
				ExecutionRefID: "c1-" + turnID, Input: input, InputHash: hash,
				Status: scenario.status, Attempt: 1, Revision: 1,
				OutputRefs: []harness.HostRef{}, CreatedAt: now, UpdatedAt: now,
			}
			external := scenario.remote
			if external {
				child = conformance.ExternalHandoffInvocation(t, store, root, turnID)
			} else if _, _, err := store.CreateInvocation(ctx, child); err != nil {
				t.Fatal(err)
			}
			root.Status = harness.InvocationFailed
			if _, err := store.UpdateInvocation(ctx, root, root.Revision); !errors.Is(err, harness.ErrConflict) {
				t.Fatalf("child dispatch fact granted parent terminal authority: %v", err)
			}
			turn.Status = harness.TurnFailed
			// All cases here deliberately retain a nonterminal child:
			// Running, WaitingInput, PausedBudget or Accepted. A root
			// with a nonterminal child cannot terminalize its Turn
			// until the child's own original lifecycle is finished.
			if _, err := store.UpdateTurn(ctx, turn, turn.Revision); !errors.Is(err, harness.ErrConflict) {
				t.Fatalf("live child was hidden by an unverified root projection: child=%s err=%v",
					scenario.status, err)
			}
			_, err := store.RetryInvocation(ctx, root.ID, root.Revision, "r2-"+turnID, now.Add(time.Second))
			if !errors.Is(err, harness.ErrConflict) {
				t.Fatalf("nonterminal native/remote child permitted Retry: %v", err)
			}
			unchanged, loadErr := store.GetInvocation(ctx, root.ID)
			if loadErr != nil || unchanged.Attempt != root.Attempt ||
				unchanged.ExecutionRefID != root.ExecutionRefID || unchanged.Status != harness.InvocationRunning {
				t.Fatalf("rejected retry mutated original Attempt: %+v err=%v", unchanged, loadErr)
			}
		})
	}
}
