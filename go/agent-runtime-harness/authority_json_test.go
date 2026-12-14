package harness

import (
	"encoding/json"
	"testing"
)

func TestAuthorityProofJSONRejectsDuplicateAndNonCanonicalFields(t *testing.T) {
	valid := json.RawMessage(`{"boundary":"cancel_scope_settled"}`)
	for _, tc := range []struct {
		name string
		raw  json.RawMessage
		want bool
	}{
		{"first-party", valid, true},
		{"whitespace", json.RawMessage(" { \"boundary\" : \"cancel_scope_settled\" } "), true},
		{"duplicated-key", json.RawMessage(`{"boundary":"unknown","boundary":"cancel_scope_settled"}`), false},
		{"escaped-duplicated-key", json.RawMessage(`{"boundary":"unknown","b\u006fundary":"cancel_scope_settled"}`), false},
		{"extra-unknown-key", json.RawMessage(`{"boundary":"cancel_scope_settled","extra":"ignored"}`), false},
		{"null-boundary", json.RawMessage(`{"boundary":null}`), false},
		{"array", json.RawMessage(`["cancel_scope_settled"]`), false},
		{"nonstring", json.RawMessage(`{"boundary":true}`), false},
		{"trailing-object", json.RawMessage(`{"boundary":"cancel_scope_settled"}{}`), false},
		{"nested-instead-of-string", json.RawMessage(`{"boundary":{"value":"cancel_scope_settled"}}`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got struct {
				Boundary string `json:"boundary"`
			}
			ok := decodeTypedAuthorityJSON(tc.raw, &got)
			if ok != tc.want {
				t.Fatalf("proof %q accepted=%v want=%v parsed=%v", tc.raw, ok, tc.want, got)
			}
			if ok && got.Boundary != "cancel_scope_settled" {
				t.Fatalf("changed first-party meaning: %v", got)
			}
		})
	}
	// The original Resolved Interaction has potentially nested Schema and
	// business Response. Duplicate keys in those nested values must not be
	// capable of making a different Host effect appear equivalent.
	original := json.RawMessage(`{"interactionID":"i","response":{"allow":true}}`)
	ambiguous := json.RawMessage(`{"interactionID":"i","response":{"allow":false,"allow":true}}`)
	if sameUniqueAuthorityJSON(original, ambiguous) {
		t.Fatal("nested duplicate business-response key was interpreted as original authority")
	}
	equivalent := json.RawMessage(`{"response":{"allow":true},"interactionID":"i"}`)
	if !sameUniqueAuthorityJSON(original, equivalent) {
		t.Fatal("different object field ordering changed identical proof meaning")
	}
}
