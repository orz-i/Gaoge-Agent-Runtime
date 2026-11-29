package conformance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
)

// ExternalHandoffInvocation seeds an exact frozen external child through the
// public Store contract. It does not issue terminal or native execution proof.
func ExternalHandoffInvocation(t *testing.T, store harness.Store, root harness.Invocation, id string) harness.Invocation {
	t.Helper()
	d := handoff.Delegation{ID: id, MemberID: "external-specialist", ChildRunID: "external-" + id, Goal: "inspect", Status: handoff.StatusQueued, Remote: true}
	digestParent := sha256.Sum256([]byte(root.TurnID + "\x00" + id + "\x00" + string(harness.ItemStarted) + "\x00"))
	parentID := "hid_" + hex.EncodeToString(digestParent[:12])
	input, err := json.Marshal(struct {
		handoff.Delegation
		HarnessRoot struct {
			InvocationID   string `json:"invocationID"`
			ExecutionRefID string `json:"executionRefID"`
			Attempt        int    `json:"attempt"`
		} `json:"harnessRoot"`
	}{d, struct {
		InvocationID   string `json:"invocationID"`
		ExecutionRefID string `json:"executionRefID"`
		Attempt        int    `json:"attempt"`
	}{root.ID, root.ExecutionRefID, root.Attempt}})
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(input)
	childID, err := harness.AgentInvocationID(root.TurnID, parentID, id)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{"delegationID": d.ID, "memberID": d.MemberID, "childRunID": d.ChildRunID, "parentRunID": root.ExecutionRefID, "goal": d.Goal, "status": d.Status, "execution": d})
	if err != nil {
		t.Fatal(err)
	}
	if _, fresh, err := store.AppendItem(t.Context(), harness.Item{ID: parentID, TurnID: root.TurnID, InvocationID: root.ID, RunID: d.ChildRunID, Kind: harness.ItemDelegation, Status: harness.ItemStarted, Payload: payload, CreatedAt: root.CreatedAt, UpdatedAt: root.UpdatedAt}); err != nil || !fresh {
		t.Fatalf("external parent: fresh=%v err=%v", fresh, err)
	}
	child := harness.Invocation{ID: childID, TurnID: root.TurnID, ParentItemID: parentID, ExecutionRefID: d.ChildRunID, Input: input, InputHash: hex.EncodeToString(digest[:]), Status: harness.InvocationAccepted, Attempt: 1, Revision: 1, CreatedAt: root.CreatedAt, UpdatedAt: root.UpdatedAt}
	child, fresh, err := store.CreateInvocation(t.Context(), child)
	if err != nil || !fresh {
		t.Fatalf("external child: fresh=%v err=%v", fresh, err)
	}
	return child
}
