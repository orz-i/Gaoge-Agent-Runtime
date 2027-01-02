package continuatione2e

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	postgresstore "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Two actual PostgreSQL connections must not observe an anonymous terminal
// as two independently settled native calls, nor turn a held model dispatch
// into fresh permission to call the same Provider after process restart.
func TestRealPostgresAnonymousHostedTerminalStaysHeldAfterRestart(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, isolatedDSN := isolatedPostgresDatabase(t, dsn)
	if err := harnesspostgres.Migrate(db); err != nil {
		t.Fatal(err)
	}
	first, err := harnesspostgres.New(db)
	if err != nil {
		t.Fatal(err)
	}
	secondDB, err := gorm.Open(postgres.Open(isolatedDSN), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := secondDB.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	_, err = harnesspostgres.New(secondDB)
	if err != nil {
		t.Fatal(err)
	}

	const turnID = "hosted-anonymous-real-turn"
	const runID = "hosted-anonymous-real-run"
	now := time.Now().UTC()
	session := harness.Session{
		ID:         "hosted-anonymous-real-session",
		HostThread: harness.HostRef{Kind: "conversation", ID: "hosted-anonymous-real-thread"},
		Actor:      kernel.ActorRef{TenantID: "tenant", ActorID: "actor"},
		Revision:   1, CreatedAt: now, UpdatedAt: now,
	}
	if _, _, err = first.CreateSession(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	config, err := harness.SealConfigSnapshot(turnID, harness.ConfigSnapshot{
		AgentSpec:    harness.AgentSpec{MaxModelOutputTokens: 128},
		SharedBudget: &budget.Limits{MaxHostedToolCalls: 2, MaxToolCalls: 2, MaxLLMCalls: 3},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = first.PutConfigSnapshot(t.Context(), config); err != nil {
		t.Fatal(err)
	}
	if _, _, err = first.CreateTurn(t.Context(), harness.Turn{
		ID: turnID, SessionID: "hosted-anonymous-real-session",
		HostTurn:         harness.HostRef{Kind: "conversation_turn", ID: "native-id-replay"},
		ConfigSnapshotID: config.ID, Status: harness.TurnRunning, Revision: 1,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = first.CreateInvocation(t.Context(), harness.Invocation{
		ID: "hosted-anonymous-real-invocation", TurnID: turnID,
		ExecutionRefID: runID, Status: harness.InvocationRunning, Attempt: 1,
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// Exercise the persisted ledger reducer, not a standalone Budget
	// execution adapter. The native Agent dispatch boundary is separately
	// covered by RejectedHostedReceiptPreservesOriginalQuota.
	ctx := t.Context()
	if err := postgresstore.Migrate(db); err != nil {
		t.Fatal(err)
	}
	firstLedger, secondLedger := postgresstore.NewKernelStore(db), postgresstore.NewKernelStore(secondDB)
	coordinator := budget.Coordinator{Store: firstLedger}
	admitSQLBudgetFixture(t, firstLedger, turnID, runID, *config.SharedBudget)
	ledger, err := firstLedger.LoadBudget(ctx, turnID)
	if err != nil {
		t.Fatal(err)
	}
	request := model.Request{
		RunID: runID, InvocationID: "original-model-request",
		Messages:    []model.Message{{Role: model.RoleUser, Content: model.TextParts("Verify only identified native calls")}},
		HostedTools: []model.HostedTool{{Key: "native.search"}},
	}
	originalHash, err := model.PhysicalRequestHash(request)
	if err != nil {
		t.Fatal(err)
	}
	allowance := 2
	request.HostedToolCallLimit = &allowance
	physicalHash, err := model.PhysicalRequestHash(request)
	if err != nil {
		t.Fatal(err)
	}
	reservation := budget.Reservation{ID: "model:" + request.InvocationID, RunID: runID,
		RequestHash: originalHash, PhysicalRequestHash: physicalHash,
		Requested: budget.Usage{LLMCalls: 1, ToolCalls: 2, HostedToolCalls: 2}}
	mutation, err := budget.PlanDispatch(ctx, ledger, reservation, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = firstLedger.SaveBudget(ctx, mutation.Next(), ledger.Revision); err != nil {
		t.Fatal(err)
	}
	_, err = coordinator.SettleModel(ctx, turnID, request, model.Response{
		Content: "repeated anonymous tool result",
		HostedToolCalls: []model.HostedToolCall{
			{ToolKey: "native.search", Status: "completed"},
			{ToolKey: "native.search", Status: "completed"},
		},
	}, nil)
	if !errors.Is(err, budget.ErrInvalidUsage) {
		t.Fatalf("anonymous terminal was settled as verifiable charge: %v", err)
	}
	if _, err = coordinator.Suspend(ctx, turnID, reservation.ID); err != nil {
		t.Fatal(err)
	}

	prior, err := secondLedger.LoadBudget(t.Context(), turnID)
	if err != nil {
		t.Fatal(err)
	}
	held := prior.Reservations["model:"+request.InvocationID]
	view := prior.View("")
	if held.Status != budget.ReservationHeld || !held.Dispatched ||
		view.Usage.HostedToolCalls != 0 || view.Reserved.HostedToolCalls != 2 ||
		view.Usage.LLMCalls != 0 || !view.UnknownUsage {
		t.Fatalf("cross-connection ledger fabricated settled hosted calls: held=%+v view=%+v", held, view)
	}
	for id := range prior.Reservations {
		if strings.HasPrefix(id, "hosted:") {
			t.Fatalf("anonymous physical results manufactured an individual hosted receipt: %s", id)
		}
	}
	// The second connection cannot acquire another dispatch for the same
	// frozen original reservation, and denial must not alter its held quota.
	if _, err = budget.PlanDispatch(ctx, prior, reservation, true); !errors.Is(err, budget.ErrLedgerConflict) {
		t.Fatalf("restart admitted unknown provider effects: %v", err)
	}

	after, err := firstLedger.LoadBudget(t.Context(), turnID)
	if err != nil || after.View("").Usage.HostedToolCalls != 0 ||
		after.View("").Reserved.HostedToolCalls != 2 || !after.View("").UnknownUsage {
		t.Fatalf("restart did not preserve unknown native budget: view=%+v err=%v", after.View(""), err)
	}
}
