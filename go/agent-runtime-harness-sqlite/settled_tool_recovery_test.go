package harnesssqlite_test

import (
	"crypto/rand"
	"path/filepath"
	"testing"

	kernelsqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/encrypted"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/conformance"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func TestNativeEffectsEncryptedKernelReopen(t *testing.T) {
	conformance.RunNativeEffectSuite(t, func(t *testing.T) (kernel.Store, func() kernel.Store) {
		store, reopen := openEncryptedKernel(t)
		return store, func() kernel.Store {
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			store = reopen()
			return store
		}
	})
}

func TestNativeExecutionBudgetEncryptedKernelReopen(t *testing.T) {
	conformance.RunExecutionBudgetSuite(t, func(t *testing.T) conformance.ExecutionBudgetStore {
		store, reopen := openEncryptedKernel(t)
		return conformance.ExecutionBudgetStore{Store: store, Ledger: store, Reopen: func(*testing.T) (kernel.Store, budget.LedgerStore) {
			fresh := reopen()
			return fresh, fresh
		}}
	})
}

func openEncryptedKernel(t *testing.T) (*kernelsqlite.Store, func() *kernelsqlite.Store) {
	t.Helper()
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clear(key[:]) })
	path := filepath.Join(testprofile.Dir(t), "kernel.sqlite")
	open := encrypted.WithKey(&key)
	original, err := kernelsqlite.CreateNewWith(t.Context(), path, open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = original.Close() })
	return original, func() *kernelsqlite.Store {
		fresh, err := kernelsqlite.OpenExistingWith(t.Context(), path, open)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fresh.Close() })
		return fresh
	}
}
