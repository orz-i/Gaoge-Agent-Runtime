package harnesssqlite_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesssqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-sqlite"
	kernelsqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

const workerPhase = "HARNESS_SQLITE_TEST_PHASE"
const workerProfile = "HARNESS_SQLITE_TEST_PROFILE"

func request() harness.StartRequest {
	return harness.StartRequest{
		HostThread: harness.HostRef{Kind: "conversation", ID: "thread"}, HostTurn: harness.HostRef{Kind: "turn", ID: "first"},
		Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}, Thread: kernel.ThreadRef{Kind: "conversation", ID: "thread"},
		Goal: "answer", Config: harness.ConfigSnapshot{Environment: harness.VersionRef{ID: "desktop", Revision: 1}, AgentSpec: harness.AgentSpec{MaxModelOutputTokens: 128, Model: "fixture"}},
	}
}

type localModel struct {
	dir   string
	phase string
}

func (m localModel) Generate(ctx context.Context, _ model.Request) (model.Response, error) {
	// This append-only file represents the observable effect of a paid call. Any
	// second call leaves durable evidence even if a replay ignores the error.
	file, err := os.OpenFile(filepath.Join(m.dir, "model.calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return model.Response{}, err
	}
	_, writeErr := file.WriteString("call\n")
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return model.Response{}, err
	}
	if m.phase == "in-model" {
		fmt.Println("at-cut")
		<-ctx.Done()
		return model.Response{}, ctx.Err()
	}
	return model.Response{Content: "answer"}, nil
}

type receiptCut struct {
	*kernelsqlite.Store
}

func (s receiptCut) Commit(ctx context.Context, id string, revision uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	snapshot, committed, err := s.Store.Commit(ctx, id, revision, m, a)
	if err == nil && m.Record.Run.Status == kernel.RunStatusCompleted {
		fmt.Println("at-cut")
		<-ctx.Done()
		return snapshot, committed, ctx.Err()
	}
	return snapshot, committed, err
}

func runnerFor(t *testing.T, host harness.Store, runs *kernelsqlite.Store, client localModel) *harness.Runner {
	t.Helper()
	var execution kernel.Store = runs
	if client.phase == "before-projection" {
		execution = receiptCut{runs}
	}
	rt, err := kernel.New(kernel.Dependencies{Store: execution})
	if err != nil {
		t.Fatal(err)
	}
	native, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: client})
	if err != nil {
		t.Fatal(err)
	}
	relations, err := runrelation.New(kernelsqlite.NewRunRelationStore(runs), nil)
	if err != nil {
		t.Fatal(err)
	}
	runner, err := harness.NewRunner(harness.Dependencies{Runtime: rt, Agent: native, Store: host, Relations: relations})
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

func TestCrashWorker(t *testing.T) {
	phase, dir := os.Getenv(workerPhase), os.Getenv(workerProfile)
	if phase == "" {
		t.Skip("subprocess worker")
	}
	host, err := harnesssqlite.OpenExisting(t.Context(), filepath.Join(dir, "harness.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close() }()
	runs, err := kernelsqlite.OpenExisting(t.Context(), filepath.Join(dir, "kernel.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = runs.Close() }()
	runner := runnerFor(t, host, runs, localModel{dir, phase})
	_, err = runner.StartAgentTurn(t.Context(), request())
	t.Fatalf("StartAgentTurn returned before cut: %v", err)
}

func TestRunnerProjectsOriginalOperationAfterProcessKill(t *testing.T) {
	for _, phase := range []string{"in-model", "before-projection"} {
		t.Run(phase, func(t *testing.T) {
			dir := testprofile.Dir(t)
			hostPath, runPath := filepath.Join(dir, "harness.sqlite"), filepath.Join(dir, "kernel.sqlite")
			host, err := harnesssqlite.CreateNew(t.Context(), hostPath)
			if err != nil {
				t.Fatal(err)
			}
			if err = host.Close(); err != nil {
				t.Fatal(err)
			}
			runs, err := kernelsqlite.CreateNew(t.Context(), runPath)
			if err != nil {
				t.Fatal(err)
			}
			if err = runs.Close(); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCrashWorker$")
			cmd.Env = append(os.Environ(), workerPhase+"="+phase, workerProfile+"="+dir)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stderr = os.Stderr
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			lines := bufio.NewScanner(out)
			var log strings.Builder
			atCut := false
			for lines.Scan() {
				if lines.Text() == "at-cut" {
					atCut = true
					break
				}
				fmt.Fprintln(&log, lines.Text())
			}
			if !atCut {
				t.Fatalf("worker missed cut: %s, scan=%v, wait=%v", log.String(), lines.Err(), cmd.Wait())
			}
			if err = cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			var killed *exec.ExitError
			if err = cmd.Wait(); !errors.As(err, &killed) {
				t.Fatalf("worker exit: %v", err)
			}

			host, err = harnesssqlite.OpenExisting(t.Context(), hostPath)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = host.Close() }()
			runs, err = kernelsqlite.OpenExisting(t.Context(), runPath)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = runs.Close() }()
			runner := runnerFor(t, host, runs, localModel{dir: dir})
			req := request()
			sessionID, err := harness.SessionID(req.HostThread)
			if err != nil {
				t.Fatal(err)
			}
			turnID, err := harness.TurnID(sessionID, req.HostTurn)
			if err != nil {
				t.Fatal(err)
			}
			owners, err := host.ListInvocations(t.Context(), turnID)
			if err != nil || len(owners) != 1 {
				t.Fatalf("original invocation: %v %+v", err, owners)
			}
			runID := owners[0].ExecutionRefID
			original, err := runs.Load(t.Context(), runID)
			if err != nil {
				t.Fatal(err)
			}
			view, err := agent.ViewState(original)
			if err != nil || len(view.ModelInvocations) != 1 {
				t.Fatalf("original model invocation: %+v %v", view, err)
			}
			effect, err := runs.LoadEffect(t.Context(), view.ModelInvocations[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			returned := phase == "before-projection"
			wantTurn, wantPhase := harness.TurnRunning, kernel.EffectPending
			if returned {
				wantTurn, wantPhase = harness.TurnCompleted, kernel.EffectConsumed
			}
			if effect.Phase != wantPhase || returned != (len(effect.Outcome) != 0) {
				t.Fatalf("wrong original operation: %+v", effect)
			}
			snap, err := runner.Refresh(t.Context(), turnID)
			if err != nil || snap.Turn.Status != wantTurn {
				t.Fatalf("project original operation: %s %v", snap.Turn.Status, err)
			}
			snap, err = runner.StartAgentTurn(t.Context(), req)
			if err != nil || snap.Turn.Status != wantTurn {
				t.Fatalf("replay original Turn: %s %v", snap.Turn.Status, err)
			}
			observed, err := runs.Load(t.Context(), runID)
			if err != nil || !reflect.DeepEqual(observed, original) {
				t.Fatalf("repair changed original Run: %+v %v", observed.Run, err)
			}
			again, err := runs.LoadEffect(t.Context(), effect.ID)
			if err != nil || !reflect.DeepEqual(again, effect) {
				t.Fatalf("repair changed original operation: %+v %v", again, err)
			}
			calls, err := os.ReadFile(filepath.Join(dir, "model.calls"))
			if err != nil || string(calls) != "call\n" {
				t.Fatalf("physical calls after replay: %q %v", calls, err)
			}
		})
	}
}
