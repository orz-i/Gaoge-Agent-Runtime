package harnesspostgres_test

import (
	"encoding/json"
	"errors"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
)

// A second Host answer cannot be committed through ResolveInteraction.
// This is enforced under the Store's original Turn/Invocation CAS for both
// Memory and SQL; the obsolete general UpdateInteraction port was removed.
func TestSQLResolveInteractionIsSoleBusinessResponseCAS(t *testing.T) {
	store := newStore(t)
	_, _, i := createWaitingInteractionFixture(t, store, "sole_response_cas")
	i.Status = harness.InteractionResolved
	i.Response = json.RawMessage(`{"ok":true}`)
	first, err := store.ResolveInteraction(t.Context(), i, i.Revision)
	if err != nil {
		t.Fatalf("first response CAS failed: %v", err)
	}
	other := first.Interaction
	other.Response = json.RawMessage(`{"ok":false}`)
	if _, err := store.ResolveInteraction(t.Context(), other, first.Interaction.Revision); !errors.Is(err, harness.ErrConflict) {
		t.Fatalf("second Host response overwrote original resolved answer: %v", err)
	}
	original, err := store.GetInteraction(t.Context(), i.ID)
	if err != nil || string(original.Response) != string(i.Response) {
		t.Fatalf("original committed response was modified: %v %+v", err, original)
	}
}
