package harness

import (
	"errors"
	"sync"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
)

func mustBudgetAdapter(t testing.TB, authority *BudgetAuthority) *agent.BoundedBudgetAdapter {
	t.Helper()
	adapter, err := authority.Adapter()
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

func TestBudgetAuthorityRequiresExactRuntimeLedgerWithoutHostFallback(t *testing.T) {
	host := NewMemoryStore()
	if _, ok := any(host).(budget.LedgerStore); ok {
		t.Fatal("Host Store exposes budget persistence")
	}
	rt, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []BudgetAuthorityDependencies{
		{Store: host, Clock: hostedBudgetClock{}},
		{Store: host, Ledgers: rt.BudgetStore(), Clock: hostedBudgetClock{}},
		{Runtime: rt, Store: host, Ledgers: memory.NewStore(), Clock: hostedBudgetClock{}},
	} {
		if _, err := NewBudgetAuthority(d); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("independent accounting accepted: %v", err)
		}
	}
	shared, err := NewBudgetAuthority(BudgetAuthorityDependencies{Runtime: rt, Store: host, Ledgers: rt.BudgetStore(), Clock: hostedBudgetClock{}})
	if err != nil || !rt.UsesLedgerStore(shared.dependencies.Ledgers) {
		t.Fatalf("original native ledger not selected: %v", err)
	}
	other, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.NewRunner(agent.Dependencies{Runtime: other, Model: budgetFixtureModelFunc(nil), BoundedBudget: mustBudgetAdapter(t, shared)}); !errors.Is(err, agent.ErrInvalidRequest) {
		t.Fatalf("foreign Runtime acquired native budget adapter: %v", err)
	}
}

// The authority is not a second executable middleware. All three callback
// roles receive the SAME native instance, even under concurrent Host setup.
func TestBudgetAuthorityHasOneNativeDriverAndNoLegacyPluginEngine(t *testing.T) {
	runtime, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	authority, err := NewBudgetAuthority(BudgetAuthorityDependencies{Runtime: runtime, Store: NewMemoryStore(), Clock: hostedBudgetClock{}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := authority.Adapter()
	if err != nil || first == nil {
		t.Fatalf("native adapter missing: %v", err)
	}
	const n = 24
	var wg sync.WaitGroup
	outputs := make([]*agent.BoundedBudgetAdapter, n)
	for i := range outputs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			adapter, e := authority.Adapter()
			if e != nil {
				t.Errorf("parallel adapter creation: %v", e)
			}
			outputs[i] = adapter
		}(i)
	}
	wg.Wait()
	for _, adapter := range outputs {
		if adapter != first {
			t.Fatal("one Host authority exposed multiple callback ticket identities")
		}
	}
	var absent *BudgetAuthority
	if _, err := absent.Adapter(); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("nil authority admitted an executor: %v", err)
	}
}
