package sqlite_test

import (
	"path/filepath"
	"testing"

	sqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/conformance"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func TestNativeEffectConformance(t *testing.T) {
	conformance.RunNativeEffectSuite(t, func(t *testing.T) (kernel.Store, func() kernel.Store) {
		path := filepath.Join(privateDir(t), "native.sqlite")
		store, err := sqlite.CreateNew(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store, func() kernel.Store {
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			next, err := sqlite.OpenExisting(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			store = next
			return next
		}
	})
}
