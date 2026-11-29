package harnesssqlite_test

import (
	"path/filepath"
	"testing"

	kernelsqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func newBudgetKernel(t *testing.T, limits budget.Limits) (string, *kernelsqlite.Store) {
	t.Helper()
	path := filepath.Join(testprofile.Dir(t), "kernel-budget.sqlite")
	store, err := kernelsqlite.CreateNew(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	rt, err := kernel.New(kernel.Dependencies{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = rt.Create(t.Context(), kernel.CreateRequest{ID: "run", Kind: "test", Goal: "original ledger fixture",
		Actor: kernel.ActorRef{TenantID: "test", ActorID: "owner"}, Thread: kernel.ThreadRef{Kind: "test", ID: "thread"}, State: []byte(`{}`),
		Budget: &budget.RunEnrollment{ScopeID: "turn", Limits: limits}}); err != nil {
		t.Fatal(err)
	}
	return path, store
}

func reopenBudgetKernel(t *testing.T, path string) *kernelsqlite.Store {
	t.Helper()
	store, err := kernelsqlite.OpenExisting(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}
