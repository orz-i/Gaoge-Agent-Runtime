package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// A completed ModelInvocation can survive a process restart. It must not
// bypass the live named-Provider physical identity hard cut on state load.
func TestPersistedNamedProviderCompletionNeedsPhysicalIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, provider, persistedID, responseID string
		valid                                   bool
	}{
		{name: "named_missing_both", provider: "audit"},
		{name: "named_persisted_missing", provider: "audit", responseID: "physical-id"},
		{name: "named_response_missing", provider: "audit", persistedID: "physical-id"},
		{name: "named_normalized_from_padded", provider: "audit", persistedID: "physical-id", responseID: " physical-id "},
		{name: "named_mismatch", provider: "audit", persistedID: "physical-id", responseID: "other-id"},
		{name: "named_valid", provider: "audit", persistedID: "physical-id", responseID: "physical-id", valid: true},
		{name: "unnamed_local_optional", valid: true},
	} {
		for _, rejected := range []bool{false, true} {
			for _, completed := range []bool{false, true} {
				name := tc.name
				if rejected {
					name += "_rejected"
				} else {
					name += "_success"
				}
				if completed {
					name += "_completed"
				} else {
					name += "_consumed"
				}
				t.Run(name, func(t *testing.T) {
					now := time.Now().UTC()
					invocation := ModelInvocation{
						ID: "inv-1", RunID: "run-1", SourceRevision: 1,
						RequestHash: strings.Repeat("b", 64), CreatedAt: now, CompletedAt: &now, ConsumedAt: &now,
						Provider: tc.provider, ProviderResponseID: tc.persistedID,
						Status: ModelInvocationConsumed,
					}
					response := model.Response{ResponseID: tc.responseID, ToolCalls: []tools.Call{{ID: "call", ToolKey: "lookup"}}, Usage: &model.Usage{InputTokens: 11, OutputTokens: 3}}
					phase := kernel.EffectConsumed
					if tc.provider != "" {
						invocation.BindingFingerprint = strings.Repeat("a", 64)
					}
					if rejected {
						invocation.ErrorCode = "model.post_generation_failed"
						response.ToolCalls = nil
					}
					if completed {
						phase = kernel.EffectRecorded
						invocation.Status = ModelInvocationCompleted
						invocation.ConsumedAt = nil
						invocation.Request = model.Request{RunID: "run-1", InvocationID: "inv-1", Messages: []model.Message{{Role: model.RoleUser, Content: model.TextParts("hello")}}}
						hash, err := modelRequestHash(invocation.Request, nil, invocation.Provider, invocation.BindingFingerprint)
						if err != nil {
							t.Fatal(err)
						}
						invocation.RequestHash = hash
					}
					seal, err := jsoncontract.SealOpaque(modelEffectEvidence, response)
					if err != nil {
						t.Fatal(err)
					}
					raw, err := json.Marshal(modelEffectReceipt{Response: response, ErrorCode: invocation.ErrorCode, Evidence: &seal})
					if err != nil {
						t.Fatal(err)
					}
					_, receiptErr := decodeModelEffect(kernel.Effect{Phase: phase, Outcome: raw}, invocation)
					if got := validModelInvocations([]ModelInvocation{invocation}) && receiptErr == nil; got != tc.valid {
						t.Fatalf("persisted named Provider identity accepted=%t want=%t response=%q stored=%q", got, tc.valid, tc.responseID, tc.persistedID)
					}
				})
			}
		}
	}
}
