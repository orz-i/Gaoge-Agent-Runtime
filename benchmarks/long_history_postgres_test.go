package runtime_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	postgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	pgdriver "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type modelFixture struct {
	calls, limit int
}

func (f *modelFixture) Generate(_ context.Context, request model.Request) (model.Response, error) {
	f.calls++
	if request.InvocationID == "" || request.RunID == "" || f.calls > f.limit {
		return model.Response{}, fmt.Errorf("unexpected model invocation %d", f.calls)
	}
	if f.calls == f.limit {
		return model.Response{Content: "verified long-history result", ResponseID: fmt.Sprintf("step-%d", f.calls)}, nil
	}
	return model.Response{Content: fmt.Sprintf("step %03d: %s", f.calls, strings.Repeat("recorded fixture evidence ", 64)), Continue: true, ResponseID: fmt.Sprintf("step-%d", f.calls)}, nil
}

func TestLongHistoryPostgresWrites(t *testing.T) {
	source, err := url.Parse(os.Getenv("GAR22_NATIVE_POSTGRES_DSN"))
	if err != nil || source.Hostname() != "127.0.0.1" || source.Port() != "55432" {
		t.Fatal("the isolated PostgreSQL test instance is required")
	}
	conf := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
	admin, err := gorm.Open(pgdriver.Open(source.String()), conf)
	if err != nil {
		t.Fatal(err)
	}
	for _, steps := range []int{100, 200} {
		t.Run(fmt.Sprint(steps), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
			defer cancel()
			schema := fmt.Sprintf("gar164_wal_%d_%d", steps, time.Now().UnixNano())
			if err := admin.WithContext(ctx).Exec("CREATE SCHEMA " + schema).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
					t.Error(err)
				}
			})
			conn := *source
			query := conn.Query()
			query.Set("search_path", schema)
			conn.RawQuery = query.Encode()
			db, err := gorm.Open(pgdriver.Open(conn.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			if err = postgres.Migrate(db.WithContext(ctx)); err != nil {
				t.Fatal(err)
			}
			store := postgres.NewKernelStore(db)
			rt, err := kernel.New(kernel.Dependencies{Store: store})
			if err != nil {
				t.Fatal(err)
			}
			fixture := &modelFixture{limit: steps}
			loop, err := agent.NewRunner(agent.Dependencies{
				Runtime: rt, Model: fixture, Limits: agent.Limits{MaxLLMCalls: steps, MaxToolCalls: 1},
				RunExecution: &agent.RunExecution{OwnerID: "isolated-fixture", LeaseDuration: 5 * time.Minute},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err = admin.WithContext(ctx).Exec("CHECKPOINT").Error; err != nil {
				t.Fatal(err)
			}
			var before string
			if err = admin.WithContext(ctx).Raw("SELECT pg_current_wal_insert_lsn()::text").Scan(&before).Error; err != nil {
				t.Fatal(err)
			}
			started := time.Now()
			current, err := loop.StartRun(ctx, agent.StartRequest{
				ID: "long-history", Model: "fixture", Goal: "Retain the recorded evidence",
				Actor:  kernel.ActorRef{TenantID: "fixture", ActorID: "runner"},
				Thread: kernel.ThreadRef{Kind: "fixture", ID: "history"},
			})
			for segment := 1; err == nil && current.Run.Status == kernel.RunStatusRunning && segment <= steps; segment++ {
				current, err = loop.Resume(ctx, current.Run.ID, current.Run.Revision)
			}
			duration := time.Since(started)
			var walBytes int64
			if walErr := admin.WithContext(ctx).Raw("SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(), ?::pg_lsn)::bigint", before).Scan(&walBytes).Error; walErr != nil {
				t.Fatal(walErr)
			}
			if err != nil || current.Run.Status != kernel.RunStatusCompleted || current.Result == nil ||
				!strings.Contains(string(current.Result.Content), "verified long-history result") || fixture.calls != steps || walBytes <= 0 {
				t.Fatalf("status=%s calls=%d revisions=%d walBytes=%d error=%v", current.Run.Status, fixture.calls, current.Run.Revision, walBytes, err)
			}
			t.Logf("steps=%d model_calls=%d run_revision=%d journal_head=%d postgres_wal_bytes=%d elapsed_ms=%d", steps, fixture.calls, current.Run.Revision, current.EventHead, walBytes, duration.Milliseconds())
		})
	}
}
