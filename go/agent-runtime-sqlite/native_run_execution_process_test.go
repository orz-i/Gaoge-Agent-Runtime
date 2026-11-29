package sqlite_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	interactionadapter "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/adapters/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/interaction"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// auditClaimAdvancesRevision intercepts the native Acquire after Resume has
// loaded its candidate Snapshot, then persists an unrelated legal CAS under
// the just-issued lease. The caller now holds a VALID epoch but STALE revision.
type auditClaimAdvancesRevision struct {
	*sqlite.Store
	did bool
}

func (w *auditClaimAdvancesRevision) BeginPhysicalExecution(ctx context.Context, p kernel.PhysicalAdmission) (kernel.PhysicalAdmissionResult, error) {
	g := p.Candidate().Grant
	var zero kernel.PhysicalAdmissionResult
	if w.did {
		return w.Store.BeginPhysicalExecution(ctx, p)
	}
	w.did = true
	rt, e := kernel.New(kernel.Dependencies{Store: w.Store})
	if e != nil {
		return zero, e
	}
	lease, e := rt.AcquireExecution(ctx, kernel.ExecutionAcquireRequest{RunID: g.ChildRunID, OwnerID: "competing-revision", LeaseDuration: time.Minute})
	if e != nil {
		return zero, e
	}
	fresh, e := rt.Load(ctx, g.ChildRunID)
	if e != nil {
		return zero, e
	}
	scoped, e := rt.WithExecution(lease)
	if e != nil {
		return zero, e
	}
	if _, e = scoped.Apply(ctx, g.ChildRunID, fresh.Run.Revision, kernel.Mutation{Status: kernel.RunStatusRunning, State: fresh.State, Checkpoint: fresh.Checkpoint, Events: []kernel.EventDraft{{Type: "simulated.concurrent.new-revision"}}}); e != nil {
		return zero, e
	}
	if e = rt.ReleaseExecution(ctx, lease); e != nil {
		return zero, e
	}
	return w.Store.BeginPhysicalExecution(ctx, p)
}

func TestNativeResumeReloadsSnapshotAfterAcquireBeforeTool(t *testing.T) {
	ctx := t.Context()
	dir := privateDir(t)
	db := filepath.Join(dir, "native-run.sqlite")
	marker := filepath.Join(dir, "effects.txt")
	store, err := sqlite.CreateNew(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rt, err := kernel.New(kernel.Dependencies{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	starter, err := nativeApprovalRunner(rt, marker, "starter")
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := starter.StartRun(ctx, agent.StartRequest{
		ID: "stale-after-claim", Actor: kernel.ActorRef{TenantID: "local", ActorID: "profile"},
		Thread: kernel.ThreadRef{Kind: "conversation", ID: "t"}, Goal: "two approvals",
		Model: "fixture", ToolKeys: []string{"publish"},
	})
	if err != nil || waiting.Run.Status != kernel.RunStatusWaitingInput {
		t.Fatalf("setup pending=%+v err=%v", waiting.Run, err)
	}
	ready, err := starter.ResolveApproval(ctx, waiting.Run.ID, waiting.Run.Revision, plugin.ApprovalResponse{Decision: plugin.ApprovalApprove})
	if err != nil || ready.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("setup ready=%+v err=%v", ready.Run, err)
	}
	before, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	wrapper := &auditClaimAdvancesRevision{Store: store}
	wrappedRT, err := kernel.New(kernel.Dependencies{Store: wrapper})
	if err != nil {
		t.Fatal(err)
	}
	runner, err := nativeApprovalRunner(wrappedRT, marker, "candidate")
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := runner.Resume(ctx, ready.Run.ID, ready.Run.Revision)
	after, readErr := os.ReadFile(marker)
	if readErr != nil {
		t.Fatal(readErr)
	}
	loaded, readErr := rt.Load(ctx, ready.Run.ID)
	if readErr != nil {
		t.Fatal(readErr)
	}
	effects := strings.Count(string(after), "tool:first-call") - strings.Count(string(before), "tool:first-call")
	t.Logf("AUDIT native Resume fresh lease BUT stale snapshot: committedRevision=%d callerRevision=%d physicalToolEffects=%d error=%v resumedStatus=%s",
		loaded.Run.Revision, ready.Run.Revision, effects, err, resumed.Run.Status)
	if effects != 0 || !errors.Is(err, kernel.ErrConflict) {
		t.Fatalf("stale snapshot executed external Tool: physical=%d err=%v", effects, err)
	}
	// A failed pre-dispatch revision check must release the newly claimed
	// segment, rather than blocking a valid recovery for the full TTL.
	recovered, claimErr := rt.AcquireExecution(ctx, kernel.ExecutionAcquireRequest{
		RunID: ready.Run.ID, OwnerID: "replacement", LeaseDuration: time.Second,
	})
	if claimErr != nil {
		t.Fatalf("stale Snapshot retained idle execution lease: %v", claimErr)
	}
	if err = rt.ReleaseExecution(ctx, recovered); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultNativeRunRejectsCompetingOwnerDuringTool(t *testing.T) {
	ctx := t.Context()
	profile := privateDir(t)
	store, err := sqlite.CreateNew(ctx, filepath.Join(profile, "mixed.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rt, err := kernel.New(kernel.Dependencies{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	approvals, err := interaction.New(rt)
	if err != nil {
		t.Fatal(err)
	}
	firstEntered := make(chan struct{})
	unblockFirst := make(chan struct{})
	var physical atomic.Int32
	reg, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{Key: "publish", Name: "Publish", InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(ctx context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			ordinal := physical.Add(1)
			if ordinal == 1 {
				close(firstEntered)
				<-unblockFirst
			}
			return tools.ExecutionResult{Content: json.RawMessage(`{"ok":true}`),
				Receipt: tools.Receipt{ExecutionID: req.Call.ID, Disposition: "committed"}}, nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(lease *agent.RunExecution) *agent.Runner {
		t.Helper()
		runner, e := agent.NewRunner(agent.Dependencies{
			Runtime: rt, Model: controlTestModel{marker: filepath.Join(profile, "model-calls.txt")},
			Catalog: reg, Executor: reg, Approvals: interactionadapter.New(approvals),
			ApprovalPolicies: []plugin.ApprovalPolicy{controlTestApprovalPolicy{}},
			DeferResumption:  true, RunExecution: lease,
		})
		if e != nil {
			t.Fatal(e)
		}
		return runner
	}
	legacy := mk(nil)
	waiting, err := legacy.StartRun(ctx, agent.StartRequest{
		ID: "mixed-opt-in", Actor: kernel.ActorRef{TenantID: "p", ActorID: "a"},
		Thread: kernel.ThreadRef{Kind: "conversation", ID: "t"}, Goal: "two tools", ToolKeys: []string{"publish"},
	})
	if err != nil || waiting.Run.Status != kernel.RunStatusWaitingInput {
		t.Fatalf("legacy start pending %+v %v", waiting.Run, err)
	}
	ready, err := legacy.ResolveApproval(ctx, waiting.Run.ID, waiting.Run.Revision, plugin.ApprovalResponse{Decision: plugin.ApprovalApprove})
	if err != nil || ready.Run.Status != kernel.RunStatusRunning {
		t.Fatalf("legacy control %+v %v", ready.Run, err)
	}
	oldDone := make(chan error, 1)
	go func() { _, e := legacy.Resume(ctx, ready.Run.ID, ready.Run.Revision); oldDone <- e }()
	select {
	case <-firstEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("legacy tool did not start")
	}
	native := mk(&agent.RunExecution{OwnerID: "native-worker", LeaseDuration: 2 * time.Minute})
	next, nativeErr := native.Resume(ctx, ready.Run.ID, ready.Run.Revision)
	// Every Tool dispatch now advances the Agent Revision to commit its
	// immutable external-effect intent, even without a RunExecution lease.
	// First prove the stale caller is rejected by CAS, then re-read under
	// the same in-flight default-native Tool and prove its owner cannot be replaced.
	current, currentErr := rt.Load(ctx, ready.Run.ID)
	if currentErr != nil {
		t.Fatal(currentErr)
	}
	_, freshNativeErr := native.Resume(ctx, ready.Run.ID, current.Run.Revision)
	_, forbiddenClaimErr := rt.AcquireExecution(ctx, kernel.ExecutionAcquireRequest{
		RunID: ready.Run.ID, OwnerID: "invalid-native-takeover", LeaseDuration: 2 * time.Minute,
	})
	close(unblockFirst)
	oldErr := <-oldDone
	t.Logf("AUDIT default-native Tool already in flight; native claim accepted=%t status=%s physical_effects=%d stale_legacy_error=%v",
		nativeErr == nil, next.Run.Status, physical.Load(), oldErr)
	if !errors.Is(nativeErr, kernel.ErrConflict) ||
		!errors.Is(freshNativeErr, agent.ErrToolOutcomeUnknown) ||
		!errors.Is(forbiddenClaimErr, kernel.ErrChildExecutionBusy) ||
		physical.Load() != 1 || oldErr != nil {
		t.Fatalf("default-native Run admitted competing execution: effects=%d stale=%v fresh=%v storeClaim=%v legacy=%v",
			physical.Load(), nativeErr, freshNativeErr, forbiddenClaimErr, oldErr)
	}
}
