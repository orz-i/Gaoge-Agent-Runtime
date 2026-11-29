package conformance

import (
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// ea1StartRuntime creates an observer over a potentially fault-injected Store.
func ea1StartRuntime(t *testing.T, s kernel.Store) *kernel.Runtime {
	t.Helper()
	r, err := kernel.New(kernel.Dependencies{Store: s})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
