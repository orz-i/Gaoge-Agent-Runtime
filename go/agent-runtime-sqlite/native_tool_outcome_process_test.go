package sqlite_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

var errToolReceiptCommit = errors.New("original Tool receipt transaction unavailable")

type rejectToolReceipt struct{ *sqlite.Store }

func (s rejectToolReceipt) Commit(ctx context.Context, id string, revision uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	for _, change := range m.Effects {
		if change.After.Kind == "tool" && change.After.Phase == kernel.EffectRecorded {
			return kernel.Snapshot{}, false, errToolReceiptCommit
		}
	}
	return s.Store.Commit(ctx, id, revision, m, a)
}

func TestNativeUnknownToolChild(t *testing.T) {
	phase := os.Getenv("GAOGE_NATIVE_UNKNOWN_PHASE")
	if phase == "" {
		return
	}
	path := os.Getenv("GAOGE_NATIVE_UNKNOWN_DB")
	marker := os.Getenv("GAOGE_NATIVE_UNKNOWN_MARKER")
	ctx := context.Background()
	var store *sqlite.Store
	var err error
	if phase == "start" {
		store, err = sqlite.CreateNew(ctx, path)
	} else {
		store, err = sqlite.OpenExisting(ctx, path)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	var elapsedClock kernel.Clock
	if phase == "offline" {
		elapsedClock = farFutureProofClock{value: time.Now().UTC().AddDate(2, 0, 0)}
	}
	var backing kernel.Store = store
	if phase == "start" {
		backing = rejectToolReceipt{store}
	}
	rt, err := kernel.New(kernel.Dependencies{Store: backing, Clock: elapsedClock})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := tools.NewRegistry([]tools.Registration{{
		Definition: tools.Definition{Key: "lookup", Name: "Lookup", InputSchema: json.RawMessage(`{"type":"object"}`)},
		Handler: tools.HandlerFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			if err := appendMarker(marker, "tool:"+req.Call.ID); err != nil {
				return tools.ExecutionResult{}, err
			}
			return tools.ExecutionResult{Content: json.RawMessage(`{"ok":true}`),
				Receipt: tools.Receipt{ExecutionID: req.Call.ID, Disposition: "committed"}}, nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	// The caller cannot supply a synthetic success. Only a trusted host
	// verifier with access to the external provider journal is configured
	// for the reconciliation process.
	var verifier agent.ToolOutcomeVerifier
	if phase == "reconcile" {
		verifier = agent.ToolOutcomeVerifierFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
			data, e := os.ReadFile(marker)
			if e != nil {
				return tools.ExecutionResult{}, e
			}
			if req.RunID != "native-unknown" || req.Call.ID != "lookup-call" ||
				strings.Count(string(data), "tool:lookup-call") != 1 {
				return tools.ExecutionResult{}, errors.New("no matching provider COMMIT receipt")
			}
			return tools.ExecutionResult{Content: json.RawMessage(`{"ok":true}`),
				Receipt: tools.Receipt{ExecutionID: req.Call.ID, Disposition: "committed"}}, nil
		})
	}
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: rt, Model: controlBudgetModel{path: marker}, Catalog: registry, Executor: registry,
		RunExecution:        &agent.RunExecution{OwnerID: "owner-" + phase, LeaseDuration: 2 * time.Minute},
		ToolOutcomeVerifier: verifier, Clock: elapsedClock,
	})
	if err != nil {
		t.Fatal(err)
	}
	switch phase {
	case "start":
		current, runErr := runner.StartRun(ctx, agent.StartRequest{
			MaxModelOutputTokens: 128,
			ID:                   "native-unknown", Actor: kernel.ActorRef{TenantID: "p", ActorID: "a"},
			Thread: kernel.ThreadRef{Kind: "conversation", ID: "t"}, Goal: "external receipt uncertain",
			ToolKeys: []string{"lookup"},
		})
		if !errors.Is(runErr, errToolReceiptCommit) || current.Run.ID != "native-unknown" {
			t.Fatalf("injected Tool receipt failure not detected: run=%+v err=%v", current.Run, runErr)
		}
	case "offline":
		// Simulate a device returning two years later. No lease timeout or
		// old transition age may grant permission to replay physical work.
		current, loadErr := rt.Load(ctx, "native-unknown")
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		original, err := rt.LoadEffect(ctx, current.Run.Frontier)
		if err != nil || original.Phase != kernel.EffectPending || original.Kind != "tool" || len(original.Outcome) != 0 {
			t.Fatalf("stable pending effect was lost after offline interval: %+v %v", original, err)
		}
		raw, openErr := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
		if openErr != nil {
			t.Fatal(openErr)
		}
		var proofs int
		queryErr := raw.QueryRow(`SELECT COUNT(*) FROM runtime_commit_proofs WHERE run_id=?`, current.Run.ID).Scan(&proofs)
		closeErr := raw.Close()
		if queryErr != nil || closeErr != nil || proofs < 2 {
			t.Fatalf("committed revision evidence not retained: proofs=%d query=%v close=%v", proofs, queryErr, closeErr)
		}
		_, resumeErr := runner.Resume(ctx, current.Run.ID, current.Run.Revision)
		if !errors.Is(resumeErr, agent.ErrToolOutcomeUnknown) {
			t.Fatalf("two-year-offline unresolved Tool was replayed: %v", resumeErr)
		}
	case "blocked":
		current, loadErr := rt.Load(ctx, "native-unknown")
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		_, runErr := runner.Resume(ctx, current.Run.ID, current.Run.Revision)
		if !errors.Is(runErr, agent.ErrToolOutcomeUnknown) {
			t.Fatalf("ambiguous Tool automatically replayed: %v", runErr)
		}
	case "reconcile":
		current, loadErr := rt.Load(ctx, "native-unknown")
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if _, invalid := runner.ReconcileToolOutcome(ctx, current.Run.ID, current.Run.Revision,
			"not-this-call"); !errors.Is(invalid, agent.ErrToolReceiptMismatch) {
			t.Fatalf("mismatched Call identity should never reach provider: %v", invalid)
		}
		recorded, recordErr := runner.ReconcileToolOutcome(ctx, current.Run.ID, current.Run.Revision,
			"lookup-call")
		if recordErr != nil || recorded.Run.Revision != current.Run.Revision+1 {
			t.Fatalf("known external receipt could not be persisted: %+v %v", recorded.Run, recordErr)
		}
		done, doneErr := runner.Resume(ctx, recorded.Run.ID, recorded.Run.Revision)
		if doneErr != nil || done.Run.Status != kernel.RunStatusCompleted {
			t.Fatalf("reconciled native Agent did not complete: %+v %v", done.Run, doneErr)
		}
	case "historical":
		// A delayed replay of the same Run cannot revive its settled Tool.
		current, loadErr := rt.Load(ctx, "native-unknown")
		if loadErr != nil || current.Run.Status != kernel.RunStatusCompleted {
			t.Fatalf("settled Run missing on historical replay: %+v %v", current.Run, loadErr)
		}
		_, resumeErr := runner.Resume(ctx, current.Run.ID, current.Run.Revision)
		if !errors.Is(resumeErr, agent.ErrRunTerminal) {
			t.Fatalf("terminal Run accepted a stale Tool replay: %v", resumeErr)
		}
	default:
		t.Fatalf("unsupported child phase: %s", phase)
	}
}

type farFutureProofClock struct{ value time.Time }

func (clock farFutureProofClock) Now() time.Time { return clock.value }

func TestNativeUnknownToolReconcilesAcrossProcessesWithoutReplay(t *testing.T) {
	profile := privateDir(t)
	db := filepath.Join(profile, "runtime.sqlite")
	marker := filepath.Join(profile, "effects.txt")
	for _, phase := range []string{"start", "offline", "blocked", "reconcile", "historical"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestNativeUnknownToolChild$")
		cmd.Env = append(os.Environ(), "GAOGE_NATIVE_UNKNOWN_PHASE="+phase,
			"GAOGE_NATIVE_UNKNOWN_DB="+db, "GAOGE_NATIVE_UNKNOWN_MARKER="+marker)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("unknown-result phase %q: %v output=%s", phase, err, out)
		}
	}
	contents, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	models, physical := 0, 0
	for _, line := range strings.Fields(string(contents)) {
		if line == "model" {
			models++
		}
		if line == "tool:lookup-call" {
			physical++
		}
	}
	if models != 2 || physical != 1 {
		t.Fatalf("reconciled Tool was reexecuted: models=%d effects=%d markers=%q", models, physical, contents)
	}
}
