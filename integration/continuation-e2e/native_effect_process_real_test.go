package continuatione2e

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	postgresadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	runtimecontext "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/context"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
	"gorm.io/gorm"
)

const nativeEffectCrashExit = 77

func TestRealPostgresNativeEffectAcrossProcessExit(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	for _, mode := range []string{"model-pending", "model-recorded", "tool-pending", "tool-recorded"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			db, isolatedDSN := isolatedPostgresDatabase(t, dsn)
			if err := postgresadapter.Migrate(db); err != nil {
				t.Fatal(err)
			}
			if err := harnesspostgres.Migrate(db); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(t.TempDir(), "effects.jsonl")
			childCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(childCtx, os.Args[0], "-test.run=^TestNativeEffectCrashProcess$", "-test.count=1")
			cmd.Env = append(os.Environ(), "TEST_POSTGRES_DSN="+isolatedDSN, "GAR_TEST_NATIVE_EFFECT_CRASH="+mode, "GAR_TEST_NATIVE_EFFECT_LOG="+log)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != nativeEffectCrashExit {
				t.Fatalf("expected exit after original dispatch or receipt: %v\n%s", err, output)
			}
			host, err := harnesspostgres.New(db)
			if err != nil {
				t.Fatal(err)
			}
			_, root := invoiceFixtureRoot(t, host)
			runs := postgresadapter.NewKernelStore(db)
			before, err := runs.Load(ctx, root.ExecutionRefID)
			if err != nil || before.Run.Status != kernel.RunStatusRunning || before.Run.Frontier == "" {
				t.Fatalf("original Run has no persisted frontier: %v %+v", err, before.Run)
			}
			kind, phase, _ := strings.Cut(mode, "-")
			original, err := runs.LoadEffect(ctx, before.Run.Frontier)
			if err != nil || original.Kind != kind || string(original.Phase) != phase {
				t.Fatalf("wrong original operation: %+v %v", original, err)
			}
			expected := []string{"model"}
			if kind == "tool" {
				expected = append(expected, "tool")
			}
			if got := readFixtureRecords[string](t, log); !reflect.DeepEqual(got, expected) {
				t.Fatalf("unexpected physical calls before restart: %v", got)
			}
			ledger, err := runs.LoadBudget(ctx, before.Run.BudgetScopeID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := runs.AcquireExecution(ctx, kernel.ExecutionAcquireRequest{
				RunID: before.Run.ID, OwnerID: "premature-recovery", LeaseDuration: time.Second,
			}); !errors.Is(err, kernel.ErrExecutionConflict) {
				t.Fatalf("crashed process's live lease allowed premature takeover: %v", err)
			}
			waitForEffectLeaseExpiry(t, db, before.Run.ID)
			peer := nativeEffectSession(t, openPostgresDatabase(t, isolatedDSN), log, mode, false)
			after, err := peer.Resume(ctx, invoiceFixtureTurn)
			persisted, loadErr := runs.Load(ctx, before.Run.ID)
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			actual, loadErr := runs.LoadBudget(ctx, before.Run.BudgetScopeID)
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			retained, loadErr := runs.LoadEffect(ctx, original.ID)
			if loadErr != nil || !reflect.DeepEqual(original.Input, retained.Input) || !reflect.DeepEqual(original.Outcome, retained.Outcome) {
				t.Fatalf("recovery changed original operation evidence: %+v %v", retained, loadErr)
			}
			if phase == "pending" {
				if err == nil || retained.Phase != kernel.EffectPending || !reflect.DeepEqual(before, persisted) || !reflect.DeepEqual(ledger, actual) {
					t.Fatalf("unknown result was replaced after restart: %v %+v", err, persisted.Run)
				}
			} else {
				if err != nil || retained.Phase != kernel.EffectConsumed || after.Turn.Status != harness.TurnCompleted || persisted.Run.Status != kernel.RunStatusCompleted {
					t.Fatalf("recorded result did not complete after restart: %v %+v", err, persisted.Run)
				}
				want := budget.Usage{LLMCalls: 1, InputTokens: 1, OutputTokens: 1, TotalTokens: 2}
				if kind == "tool" {
					expected = append(expected, "model")
					want = budget.Usage{LLMCalls: 2, InputTokens: 2, OutputTokens: 2, TotalTokens: 4, ToolCalls: 1}
				}
				if usage := actual.View(before.Run.ID).Usage; usage != want {
					t.Fatalf("reopened Run did not retain exact usage: got=%+v want=%+v", usage, want)
				}
				if replay, err := peer.Refresh(ctx, invoiceFixtureTurn); err != nil || replay.Turn.Revision != after.Turn.Revision {
					t.Fatalf("terminal projection changed on refresh: %v %+v", err, replay.Turn)
				}
			}
			if got := readFixtureRecords[string](t, log); !reflect.DeepEqual(got, expected) {
				t.Fatalf("physical operation repeated after restart: got=%v want=%v", got, expected)
			}
		})
	}
}

func TestNativeEffectCrashProcess(t *testing.T) {
	mode := os.Getenv("GAR_TEST_NATIVE_EFFECT_CRASH")
	if mode == "" {
		t.Skip("subprocess helper")
	}
	db := openPostgresDatabase(t, os.Getenv("TEST_POSTGRES_DSN"))
	session := nativeEffectSession(t, db, os.Getenv("GAR_TEST_NATIVE_EFFECT_LOG"), mode, true)
	_, err := session.Prompt(t.Context(), invoiceFixtureTurn, "Calculate the final amount.")
	t.Fatalf("process missed its native effect boundary: %v", err)
}

type nativeEffectCrashStore struct {
	*postgresadapter.KernelStore
	mode string
}

func (s nativeEffectCrashStore) Commit(ctx context.Context, id string, rev uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	snapshot, revoked, err := s.KernelStore.Commit(ctx, id, rev, m, a)
	if err == nil {
		for _, effect := range m.Effects {
			if s.mode == effect.After.Kind+"-recorded" && effect.After.Phase == kernel.EffectRecorded {
				os.Exit(nativeEffectCrashExit)
			}
		}
	}
	return snapshot, revoked, err
}

type nativeEffectProcessModel struct {
	mode string
	log  string
}

func (p nativeEffectProcessModel) Generate(_ context.Context, q model.Request) (model.Response, error) {
	if err := appendFixtureRecord(p.log, "model"); err != nil {
		return model.Response{}, err
	}
	if p.mode == "model-pending" {
		os.Exit(nativeEffectCrashExit)
	}
	response := model.Response{Content: "5800", Usage: &model.Usage{InputTokens: 1, OutputTokens: 1}}
	if strings.HasPrefix(p.mode, "tool-") && !invoiceFixtureHasToolResult(q.Messages, "subtotal") {
		response.Content = ""
		response.ToolCalls = []tools.Call{{ID: "subtotal", ToolKey: "invoice.calculate", Arguments: json.RawMessage(`{}`)}}
	}
	return response, nil
}

func nativeEffectSession(t *testing.T, db *gorm.DB, log, mode string, crash bool) *harness.SessionClient {
	t.Helper()
	hs, err := harnesspostgres.New(db)
	if err != nil {
		t.Fatal(err)
	}
	backing := postgresadapter.NewKernelStore(db)
	var store kernel.Store = backing
	if crash {
		store = nativeEffectCrashStore{backing, mode}
	}
	rt, err := kernel.New(kernel.Dependencies{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	clientMode := mode
	if !crash && mode == "model-pending" {
		clientMode = ""
	}
	options := invoiceFixtureSessionOptions()
	options.Config = harness.ConfigSnapshot{
		AgentSpec:    harness.AgentSpec{Model: "fixture", MaxModelOutputTokens: 128},
		SharedBudget: &budget.Limits{MaxLLMCalls: 2, MaxToolCalls: 1},
	}
	if crash {
		options.Transcript = harness.TranscriptSourceFunc(func(_ context.Context, _, turn harness.HostRef, prompt string) (*harness.ContextSeed, error) {
			const id = "invoice-user"
			return &harness.ContextSeed{SourcePath: []string{id}, Entries: []runtimecontext.Entry{{
				ID: id, SourceID: id, TurnID: turn.ID, Required: true,
				Message: model.Message{Role: model.RoleUser, Content: model.TextParts(prompt)},
			}}}, nil
		})
	}
	var localTools []harness.SessionTool
	if strings.HasPrefix(mode, "tool-") {
		localTools = []harness.SessionTool{{
			Registration: tools.Registration{
				Definition: tools.Definition{Key: "invoice.calculate", Name: "calculate", InputSchema: json.RawMessage(`{"type":"object"}`)},
				Handler: tools.HandlerFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
					if err := appendFixtureRecord(log, "tool"); err != nil {
						return tools.ExecutionResult{}, err
					}
					if crash && mode == "tool-pending" {
						os.Exit(nativeEffectCrashExit)
					}
					return tools.ExecutionResult{Content: json.RawMessage(`{"subtotal":5100}`), Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: "committed"}}, nil
				}),
			},
			Policy: harness.ToolPolicySnapshot{DefinitionVersion: "v1", ApprovalMode: "never", SideEffectLevel: "write"},
		}}
	}
	session, err := harness.OpenAgentSession(harness.AgentSessionOptions{
		Runtime: rt, Store: hs, Session: options, LocalTools: localTools, Model: nativeEffectProcessModel{mode: clientMode, log: log},
		Context: harness.AgentSessionContextOptions{ResolveWindow: func(context.Context, model.Request) (runtimecontext.ModelWindow, error) {
			return runtimecontext.ModelWindow{ContextTokens: 12000, ReservedOutputTokens: 128}, nil
		}},
		Execution: agent.ExecutionPolicy{
			Model: agent.CallPolicy{Timeout: time.Second, MaxAttempts: 1, MaxConcurrency: 1},
			Tool:  agent.CallPolicy{Timeout: time.Second, MaxAttempts: 1, MaxConcurrency: 1},
		},
		RunExecution: &agent.RunExecution{OwnerID: "native-recovery", LeaseDuration: 3 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func waitForEffectLeaseExpiry(t *testing.T, db *gorm.DB, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		lease := readFixtureLease(t, ctx, db, id)
		if lease.ExecutionExpiresAt == nil || !lease.StoreNow.Before(*lease.ExecutionExpiresAt) {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
}
