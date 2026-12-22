package harnesssqlite_test

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesssqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-sqlite"
	kernelsqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
)

func TestPrepareDesktopTurnNeverDispatchesAndResumesOriginal(t *testing.T) {
	ctx := t.Context()
	dir := testprofile.Dir(t)
	hostFile, runFile := filepath.Join(dir, "harness.sqlite"), filepath.Join(dir, "kernel.sqlite")
	host, err := harnesssqlite.CreateNew(ctx, hostFile)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := kernelsqlite.CreateNew(ctx, runFile)
	if err != nil {
		t.Fatal(err)
	}
	input := request()
	input.HostTurn.Kind = harness.DesktopHostTurnKind
	input.RequestID = "client-distinct-from-host"
	runner := runnerFor(t, host, runs, localModel{dir: dir})
	p, err := runner.PrepareAgentTurn(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	root, ok := harness.TopLevelInvocation(p)
	if !ok || !regexp.MustCompile("^exec_[a-f0-9]{32}$").MatchString(root.ExecutionRefID) {
		t.Fatalf("bad invocation %+v", root)
	}
	native, err := runs.Load(ctx, root.ExecutionRefID)
	if err != nil || native.Run.RequestID != input.RequestID {
		t.Fatalf("no prepared native identity %+v %v", native, err)
	}
	if _, err = os.Stat(filepath.Join(dir, "model.calls")); !os.IsNotExist(err) {
		t.Fatal("prepare dispatched a model", err)
	}
	if err = host.Close(); err != nil {
		t.Fatal(err)
	}
	if err = runs.Close(); err != nil {
		t.Fatal(err)
	}
	host, err = harnesssqlite.OpenExisting(ctx, hostFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := host.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	runs, err = kernelsqlite.OpenExisting(ctx, runFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := runs.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	runner = runnerFor(t, host, runs, localModel{dir: dir})
	q, err := runner.PrepareAgentTurn(ctx, input)
	if err != nil || q.Turn.ID != p.Turn.ID {
		t.Fatal("prepare replay changed identity", err)
	}
	changed := input
	changed.Goal = "different"
	if _, err = runner.PrepareAgentTurn(ctx, changed); err == nil {
		t.Fatal("accepted changed request")
	}
	q, err = runner.ResumeTurnAtRevision(ctx, p.Turn.ID, root.ExecutionRefID, native.Run.Revision)
	if err != nil || q.Turn.Status != harness.TurnCompleted {
		t.Fatalf("resume failed: %+v %v", q.Turn, err)
	}
	called, err := os.ReadFile(filepath.Join(dir, "model.calls"))
	if err != nil || string(called) != "call\n" {
		t.Fatalf("model was not called exactly once: %q %v", called, err)
	}
}
