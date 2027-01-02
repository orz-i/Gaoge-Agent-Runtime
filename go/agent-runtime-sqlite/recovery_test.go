package sqlite_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	sqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type fixtureModel struct {
	marker   string
	withTool bool
}

func (m fixtureModel) Generate(_ context.Context, request model.Request) (model.Response, error) {
	if err := appendMarker(m.marker, "model"); err != nil {
		return model.Response{}, err
	}
	if m.withTool {
		for _, message := range request.Messages {
			if message.Role == model.RoleTool {
				return model.Response{Content: "finished after tool", Usage: &model.Usage{InputTokens: 3, OutputTokens: 2}}, nil
			}
		}
		return model.Response{
			ToolCalls: []tools.Call{{ID: "call-1", ToolKey: "lookup", Arguments: json.RawMessage(`{}`)}},
			Usage:     &model.Usage{InputTokens: 3, OutputTokens: 2},
		}, nil
	}
	return model.Response{Content: "done", Usage: &model.Usage{InputTokens: 3, OutputTokens: 2}}, nil
}

type failAfterCommitStore struct {
	*sqlite.Store
	point string
}

func (s failAfterCommitStore) Create(ctx context.Context, record kernel.Record, events []kernel.EventDraft) (kernel.Snapshot, error) {
	snap, err := s.Store.Create(ctx, record, events)
	if err == nil && s.point == "create" {
		os.Exit(75) // Crash after durable commit and before first drive.
	}
	return snap, err
}

func (s failAfterCommitStore) Commit(commitCtx context.Context, commitID string, commitRev uint64, commitMutation kernel.StoreMutation, commitAuth kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	exit := 0
	for _, change := range commitMutation.Effects {
		if change.After.Phase != kernel.EffectRecorded {
			continue
		}
		switch {
		case s.point == "model_sent" && change.After.Kind == "model":
			os.Exit(76) // The provider returned, but the outcome was not committed.
		case s.point == "model_receipt" && change.After.Kind == "model":
			exit = 77
		case s.point == "tool_receipt" && change.After.Kind == "tool":
			exit = 78
		}
	}
	if s.point == "completed" && commitMutation.Record.Run.Status == kernel.RunStatusCompleted {
		exit = 79
	}
	snap, committed, err := s.Store.Commit(commitCtx, commitID, commitRev, commitMutation, commitAuth)
	if err == nil && exit != 0 {
		os.Exit(exit)
	}
	return snap, committed, err
}

// TestAgentCrashSubprocess runs in an isolated OS process. os.Exit simulates
// a killed app without any deferred Close, exactly as an embedded host may die.
func TestAgentCrashSubprocess(t *testing.T) {
	ctx := context.Background()
	phase := os.Getenv("GAOGE_SQLITE_SUBPROCESS_PHASE")
	if phase == "" {
		return
	}
	path := os.Getenv("GAOGE_SQLITE_SUBPROCESS_DB")
	marker := os.Getenv("GAOGE_SQLITE_SUBPROCESS_MARKER")
	withTool := os.Getenv("GAOGE_SQLITE_SUBPROCESS_TOOL") == "1"
	reopening := strings.HasPrefix(phase, "resume")
	var store *sqlite.Store
	var err error
	if reopening {
		store, err = sqlite.OpenExisting(ctx, path)
	} else {
		store, err = sqlite.CreateNew(ctx, path)
	}
	if err != nil {
		t.Fatal(err)
	}
	// No defer: crash phases must exit without running cleanup.
	var runtimeStore kernel.Store = store
	if !reopening {
		runtimeStore = failAfterCommitStore{Store: store, point: phase}
	}
	runtime, err := kernel.New(kernel.Dependencies{Store: runtimeStore})
	if err != nil {
		t.Fatal(err)
	}
	var registry *tools.Registry
	if withTool {
		registry, err = tools.NewRegistry([]tools.Registration{{
			Definition: tools.Definition{
				Key: "lookup", Name: "Lookup", InputSchema: json.RawMessage(`{"type":"object"}`),
			},
			Handler: tools.HandlerFunc(func(ctx context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
				if err := appendMarker(marker, "tool"); err != nil {
					return tools.ExecutionResult{}, err
				}
				return tools.ExecutionResult{
					Content: json.RawMessage(`{"value":"ok"}`),
					Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: "committed"},
				}, nil
			}),
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	runner, err := agent.NewRunner(agent.Dependencies{
		Runtime: runtime, Model: fixtureModel{marker: marker, withTool: withTool},
		Catalog: registry, Executor: registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reopening {
		defer func() { _ = store.Close() }()
		current, err := runtime.Load(ctx, "crash-agent")
		if err != nil {
			t.Fatal(err)
		}
		var original kernel.Effect
		if current.Run.Frontier != "" {
			original, err = runtime.LoadEffect(ctx, current.Run.Frontier)
			if err != nil {
				t.Fatal(err)
			}
		}
		if phase == "resume_unknown" || phase == "resume_terminal" {
			want := agent.ErrRunTerminal
			if phase == "resume_unknown" {
				want = agent.ErrModelOutcomeUnknown
				if original.Phase != kernel.EffectPending || len(original.Outcome) != 0 {
					t.Fatalf("unknown operation has no original pending fact: %+v", original)
				}
			}
			_, err := runner.Resume(ctx, current.Run.ID, current.Run.Revision)
			if !errors.Is(err, want) {
				t.Fatalf("resume = %v, want %v", err, want)
			}
			after, err := runtime.Load(ctx, current.Run.ID)
			if err != nil || !reflect.DeepEqual(after, current) {
				t.Fatalf("blocked resume changed original Run: %v", err)
			}
			if original.ID != "" {
				still, err := runtime.LoadEffect(ctx, original.ID)
				if err != nil || !reflect.DeepEqual(still, original) {
					t.Fatalf("blocked resume changed original operation: %+v %v", still, err)
				}
			}
			return
		}
		for current.Run.Status == kernel.RunStatusRunning {
			next, err := runner.Resume(ctx, current.Run.ID, current.Run.Revision)
			if err != nil || next.Run.Revision <= current.Run.Revision {
				t.Fatalf("resume without progress: %+v %v", next.Run, err)
			}
			current = next
		}
		if current.Run.Status != kernel.RunStatusCompleted {
			t.Fatalf("resume failed to complete: %+v", current.Run)
		}
		if original.ID != "" {
			consumed, err := runtime.LoadEffect(ctx, original.ID)
			if err != nil || original.Phase != kernel.EffectRecorded || consumed.Phase != kernel.EffectConsumed ||
				!bytes.Equal(original.Input, consumed.Input) || !bytes.Equal(original.Outcome, consumed.Outcome) {
				t.Fatalf("resume changed original operation: %+v %v", consumed, err)
			}
		}
		return
	}
	request := agent.StartRequest{
		MaxModelOutputTokens: 128,
		ID:                   "crash-agent", Actor: kernel.ActorRef{TenantID: "local", ActorID: "profile-1"},
		Thread: kernel.ThreadRef{Kind: "conversation", ID: "thread"},
		Goal:   "complete durable work", Model: "fixture",
	}
	if withTool {
		request.ToolKeys = []string{"lookup"}
	}
	_, err = runner.StartRun(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	// The crash interceptor must have stopped this process.
	t.Fatal("crash interception did not occur")
}

func subprocess(t *testing.T, path, marker, phase string, withTool bool, expectedExit int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAgentCrashSubprocess$")
	toolFlag := "0"
	if withTool {
		toolFlag = "1"
	}
	cmd.Env = append(os.Environ(),
		"GAOGE_SQLITE_SUBPROCESS_PHASE="+phase,
		"GAOGE_SQLITE_SUBPROCESS_DB="+path,
		"GAOGE_SQLITE_SUBPROCESS_MARKER="+marker,
		"GAOGE_SQLITE_SUBPROCESS_TOOL="+toolFlag)
	output, err := cmd.CombinedOutput()
	if expectedExit == 0 {
		if err != nil {
			t.Fatalf("phase=%s err=%v output=%s", phase, err, output)
		}
		return
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != expectedExit {
		t.Fatalf("phase=%s exit=%v want=%d output=%s", phase, err, expectedExit, output)
	}
}

func TestAgentCrashAndResumeInNewProcess(t *testing.T) {
	for _, tc := range []struct {
		name          string
		crash         string
		exitCode      int
		withTool      bool
		models, tools int
	}{
		{name: "after-create", crash: "create", exitCode: 75, models: 1},
		{name: "after-model-send", crash: "model_sent", exitCode: 76, models: 1},
		{name: "after-model-receipt", crash: "model_receipt", exitCode: 77, models: 1},
		{name: "after-tool-receipt", crash: "tool_receipt", exitCode: 78, withTool: true, models: 2, tools: 1},
		{name: "after-terminal-consumption", crash: "completed", exitCode: 79, models: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(privateDir(t), "runtime.sqlite")
			marker := filepath.Join(privateDir(t), "calls.log")
			subprocess(t, path, marker, tc.crash, tc.withTool, tc.exitCode)
			// Set the same persisted expiry the SQLite clock would observe after
			// TTL. The process really exited, so it cannot release its lease.
			raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
			if err != nil {
				t.Fatal(err)
			}
			_, expiryErr := raw.Exec(`UPDATE runtime_runs SET execution_expiry_ms=1 WHERE execution_expiry_ms>0`)
			if err := errors.Join(expiryErr, raw.Close()); err != nil {
				t.Fatal(err)
			}
			// A different OS process (new Store, Kernel and Runner) resumes.
			phase := "resume"
			if tc.crash == "model_sent" {
				phase = "resume_unknown"
			}
			if tc.crash == "completed" {
				phase = "resume_terminal"
			}
			subprocess(t, path, marker, phase, tc.withTool, 0)
			data, err := os.ReadFile(marker)
			if err != nil {
				t.Fatal(err)
			}
			var models, toolCalls int
			for _, line := range strings.Fields(string(data)) {
				switch line {
				case "model":
					models++
				case "tool":
					toolCalls++
				default:
					t.Fatalf("unexpected marker %q", line)
				}
			}
			if models != tc.models || toolCalls != tc.tools {
				t.Fatalf("replayed external effect: model calls=%d want=%d tool calls=%d want=%d", models, tc.models, toolCalls, tc.tools)
			}
			stored, err := sqlite.OpenExisting(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = stored.Close() }()
			snapshot, err := stored.Load(t.Context(), "crash-agent")
			wantStatus := kernel.RunStatusCompleted
			if phase == "resume_unknown" {
				wantStatus = kernel.RunStatusRunning
			}
			if err != nil || snapshot.Run.Status != wantStatus {
				t.Fatalf("reopened completion=%+v err=%v", snapshot.Run, err)
			}
		})
	}
}
