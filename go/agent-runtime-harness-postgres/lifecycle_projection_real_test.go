package harnesspostgres_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres/conformance"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// A second physical PostgreSQL connection must not evade the terminal-status
// predicate on UpdateInvocation, even with the current expected Revision.
func TestRealPostgresTerminalInvocationFenceAcrossConnections(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, isolatedDSN := openIsolatedHarnessPostgres(t, dsn)
	if err := harnesspostgres.Migrate(db); err != nil {
		t.Fatal(err)
	}
	first, err := harnesspostgres.New(db)
	if err != nil {
		t.Fatal(err)
	}
	secondDB, err := gorm.Open(postgres.Open(isolatedDSN), realHarnessPostgresTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	secondSQL, err := secondDB.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = secondSQL.Close() }()
	second, err := harnesspostgres.New(secondDB)
	if err != nil {
		t.Fatal(err)
	}
	// Original native rejection is projected only by the public Runner.
	r, _, _, req := conformance.Backend(func(*testing.T) conformance.Fixture { return generationWithHost(first) }).RejectedRoot(t)
	failed, startErr := r.StartAgentTurn(t.Context(), req)
	settled, ok := harness.TopLevelInvocation(failed)
	if !ok || startErr == nil || settled.Status != harness.InvocationFailed || failed.Turn.Status != harness.TurnFailed {
		t.Fatalf("native original failure: %+v %v", failed.Turn, startErr)
	}

	for _, staleStatus := range []harness.InvocationStatus{
		harness.InvocationRunning, harness.InvocationCompleted, harness.InvocationCancelled,
	} {
		stale, readErr := second.GetInvocation(t.Context(), settled.ID)
		if readErr != nil {
			t.Fatal(readErr)
		}
		stale.Status = staleStatus
		stale.UpdatedAt = stale.UpdatedAt.Add(time.Second)
		if _, updateErr := second.UpdateInvocation(t.Context(), stale, stale.Revision); !errors.Is(updateErr, harness.ErrConflict) {
			t.Fatalf("second connection accepted terminal rewrite to %s: %v", staleStatus, updateErr)
		}
		persisted, readErr := first.GetInvocation(t.Context(), settled.ID)
		if readErr != nil || persisted.Status != settled.Status || persisted.Revision != settled.Revision ||
			persisted.Attempt != settled.Attempt {
			t.Fatalf("terminal authority changed: before=%+v after=%+v err=%v", settled, persisted, readErr)
		}
	}

	same, err := second.GetInvocation(t.Context(), settled.ID)
	if err != nil {
		t.Fatal(err)
	}
	same.ErrorDetail = "updated after durable terminal failure"
	same.UpdatedAt = same.UpdatedAt.Add(time.Second)
	updated, err := second.UpdateInvocation(t.Context(), same, same.Revision)
	if err != nil || updated.Status != harness.InvocationFailed || updated.Revision != settled.Revision+1 {
		t.Fatalf("same-terminal repair unexpectedly rejected: result=%+v err=%v", updated, err)
	}
}
