package sqlite_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type walFixtureModel struct {
	steps int
	calls int
}

func (m *walFixtureModel) Generate(_ context.Context, req model.Request) (model.Response, error) {
	m.calls++
	step := 1
	for _, msg := range req.Messages {
		if msg.Role == model.RoleTool {
			step++
		}
	}
	response := model.Response{Content: "complete", ResponseID: fmt.Sprintf("model-%d", m.calls)}
	if step <= m.steps {
		id := fmt.Sprintf("read-%d", step)
		response.Content = ""
		response.ToolCalls = []tools.Call{{ID: id, ToolKey: "read", Arguments: json.RawMessage(fmt.Sprintf(`{"step":%d}`, step))}}
	}
	return response, nil
}

func BenchmarkSQLiteLongAgentWAL(b *testing.B) {
	const steps, payloadBytes = 50, 1024
	ctx := context.Background()
	body, err := json.Marshal(map[string]string{"text": strings.Repeat("x", payloadBytes)})
	if err != nil {
		b.Fatal(err)
	}
	// Keep the full frame stream available until sizing. Both revisions use
	// the profile's normal commit path and the same connection pragmas.
	open := func(uri url.URL) (*sql.DB, error) {
		query := uri.Query()
		query.Add("_pragma", "wal_autocheckpoint(0)")
		uri.RawQuery = query.Encode()
		return sql.Open("sqlite", uri.String())
	}
	var totalWAL, totalState, totalCommits int64
	b.ReportAllocs()
	for range b.N {
		b.StopTimer()
		path := filepath.Join(testprofile.Dir(b), "long-agent.sqlite")
		store, err := sqlite.CreateNewWith(ctx, path, open)
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = store.Close() })
		modelClient := &walFixtureModel{steps: steps}
		executed := make(map[string]bool, steps)
		registry, err := tools.NewRegistry([]tools.Registration{{
			Definition: tools.Definition{Key: "read", Name: "Read", InputSchema: json.RawMessage(`{"type":"object","properties":{"step":{"type":"integer"}},"required":["step"]}`)},
			Handler: tools.HandlerFunc(func(_ context.Context, req tools.ExecutionRequest) (tools.ExecutionResult, error) {
				if executed[req.Call.ID] {
					return tools.ExecutionResult{}, fmt.Errorf("replayed %s", req.Call.ID)
				}
				executed[req.Call.ID] = true
				return tools.ExecutionResult{Content: body, Receipt: tools.Receipt{ExecutionID: req.Call.ID, Disposition: "committed"}}, nil
			}),
		}})
		if err != nil {
			b.Fatal(err)
		}
		rt, err := kernel.New(kernel.Dependencies{Store: store})
		if err != nil {
			b.Fatal(err)
		}
		loop, err := agent.NewRunner(agent.Dependencies{
			Runtime: rt, Model: modelClient, Catalog: registry, Executor: registry,
			Limits: agent.Limits{MaxLLMCalls: steps + 1, MaxToolCalls: steps},
		})
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		finished, err := loop.StartRun(ctx, agent.StartRequest{
			MaxModelOutputTokens: 128,
			ID:                   "wal-fixture", Goal: "Read the fixture sequence", Model: "fixture", ToolKeys: []string{"read"},
			Actor: kernel.ActorRef{TenantID: "fixture", ActorID: "operator"}, Thread: kernel.ThreadRef{Kind: "benchmark", ID: "wal"},
		})
		b.StopTimer()
		if err != nil || finished.Run.Status != kernel.RunStatusCompleted || len(executed) != steps || modelClient.calls != steps+1 {
			b.Fatalf("workload diverged: status=%s model=%d tool=%d err=%v", finished.Run.Status, modelClient.calls, len(executed), err)
		}
		wal, err := os.Stat(path + "-wal")
		if err != nil {
			b.Fatal(err)
		}
		totalWAL += wal.Size()
		totalState += int64(len(finished.State))
		totalCommits += int64(finished.Run.Revision)
		if err := store.Close(); err != nil {
			b.Fatal(err)
		}
		reopened, err := sqlite.OpenExistingWith(ctx, path, open)
		if err != nil {
			b.Fatal(err)
		}
		persisted, loadErr := reopened.Load(ctx, finished.Run.ID)
		closeErr := reopened.Close()
		if loadErr != nil || closeErr != nil || persisted.Run.Revision != finished.Run.Revision || !bytes.Equal(persisted.State, finished.State) {
			b.Fatalf("reopen changed original state: load=%v close=%v", loadErr, closeErr)
		}
	}
	b.ReportMetric(float64(totalWAL)/float64(b.N), "WAL_B/op")
	b.ReportMetric(float64(totalState)/float64(b.N), "state_B/op")
	b.ReportMetric(float64(totalCommits)/float64(b.N), "commits/op")
}
