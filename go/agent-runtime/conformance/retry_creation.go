package conformance

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func runNativeRetryCreation(t *testing.T, factory func(*testing.T) ExecutionBudgetStore) {
	ctx := t.Context()
	f := factory(t)
	rt := ea1StartRuntime(t, f.Store)
	request := kernel.CreateRequest{
		ID: "prior", Kind: "agent", Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "actor"},
		Thread: kernel.ThreadRef{Kind: "test", ID: "thread"}, Goal: "test", State: json.RawMessage(`{}`), ExecutionRequired: true,
	}
	prior, err := rt.Create(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	retry := request
	retry.ID, retry.RetryOf = "retry", prior.Run.ID
	negative := kernel.RunCreationDecision{RunID: retry.ID, RetryOf: retry.RetryOf, Status: kernel.RunStatusCancelled}
	for _, predecessor := range []string{"missing", prior.Run.ID} {
		retry.RetryOf, negative.RetryOf = predecessor, predecessor
		if _, err = rt.Create(ctx, retry); !errors.Is(err, kernel.ErrConflict) {
			t.Fatalf("Create admitted work without a terminal predecessor: %v", err)
		}
		if _, err = rt.DecideBeforeCreate(ctx, negative); !errors.Is(err, kernel.ErrConflict) {
			t.Fatalf("DecideBeforeCreate admitted a negative identity without a terminal predecessor: %v", err)
		}
		if _, err = rt.LoadCreationDecision(ctx, retry.ID); !errors.Is(err, kernel.ErrNotFound) {
			t.Fatalf("Failed Retry left an identity: %v", err)
		}
	}
	if _, err = rt.Cancel(ctx, prior.Run.ID, prior.Run.Revision, "stop"); err != nil {
		t.Fatal(err)
	}
	owner := request
	owner.ID = "owner"
	if _, err = rt.Create(ctx, owner); err != nil {
		t.Fatal(err)
	}
	child, remote := retry, retry
	child.LogicalParentRunID, remote.Kind = owner.ID, "agent.remote"
	for _, invalid := range []kernel.CreateRequest{child, remote} {
		if _, err = rt.Create(ctx, invalid); !errors.Is(err, kernel.ErrInvalidInput) {
			t.Fatalf("Create admitted a child or remote Retry: %+v %v", invalid, err)
		}
	}
	childDecision := negative
	childDecision.LogicalParentRunID, childDecision.OriginFingerprint = owner.ID, kernel.Digest("child")
	if _, err = rt.DecideBeforeCreate(ctx, childDecision); !errors.Is(err, kernel.ErrInvalidInput) {
		t.Fatalf("DecideBeforeCreate admitted a negative child Retry: %v", err)
	}
	if got, err := rt.DecideBeforeCreate(ctx, negative); err != nil || got != negative {
		t.Fatalf("Cancel-before-create rejected a terminal predecessor: %+v %v", got, err)
	}
	if f.Reopen != nil {
		store, _ := f.Reopen(t)
		rt = ea1StartRuntime(t, store)
	}
	if _, err = rt.Create(ctx, retry); !errors.Is(err, kernel.ErrCreationCancelled) {
		t.Fatalf("Create overrode the negative identity: %v", err)
	}
	wrong := negative
	wrong.RetryOf = "different"
	if _, err = rt.DecideBeforeCreate(ctx, wrong); !errors.Is(err, kernel.ErrConflict) {
		t.Fatalf("Negative identity accepted a different selection: %v", err)
	}
	retry.ID, retry.RetryOf = "next", negative.RunID
	if _, err = rt.Create(ctx, retry); err != nil {
		t.Fatalf("Create could not Retry a negative identity: %v", err)
	}
}
