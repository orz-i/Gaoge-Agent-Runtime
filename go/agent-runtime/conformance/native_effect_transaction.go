package conformance

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

type captureEffectAdmission struct {
	kernel.Store
	before kernel.Snapshot
	effect kernel.Effect
}

func (s *captureEffectAdmission) Commit(ctx context.Context, id string, revision uint64, m kernel.StoreMutation, a kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	for _, update := range m.Effects {
		if s.effect.ID == "" && update.Before == nil && update.After.Kind == "model" {
			before, err := s.Load(ctx, id)
			if err != nil {
				return kernel.Snapshot{}, false, err
			}
			s.before, s.effect = before, update.After
		}
	}
	return s.Store.Commit(ctx, id, revision, m, a)
}

// RunEffectAdmissionCommitRollback probes a real deferred constraint failure
// during Effect admission. disarm removes the failing trigger for the retry.
func RunEffectAdmissionCommitRollback(t *testing.T, backing kernel.Store, disarm func()) {
	t.Helper()
	ctx := t.Context()
	store := &captureEffectAdmission{Store: backing}
	runtime, err := kernel.New(kernel.Dependencies{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	runner, err := agent.NewRunner(agent.Dependencies{Runtime: runtime, Model: nativeModel(func(context.Context, model.Request) (model.Response, error) {
		calls++
		return model.Response{Content: "original result", ResponseID: "one-provider-result"}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	_, err = runner.StartRun(ctx, nativeRequest("deferred-model-commit"))
	if err == nil || calls != 0 || store.effect.ID == "" || store.before.Run.Frontier != "" {
		t.Fatalf("failed admission allowed dispatch or missed the fault: effect=%+v calls=%d err=%v", store.effect, calls, err)
	}
	after, err := runtime.Load(ctx, store.before.Run.ID)
	if err != nil || !reflect.DeepEqual(after, store.before) {
		t.Fatalf("failed COMMIT changed the original Run: %+v %v", after.Run, err)
	}
	if _, err := runtime.LoadEffect(ctx, store.effect.ID); !errors.Is(err, kernel.ErrNotFound) {
		t.Fatalf("failed COMMIT published an Effect: %v", err)
	}
	events, err := store.ListEvents(ctx, after.Run.ID, after.EventHead, 10)
	if err != nil || len(events) != 0 {
		t.Fatalf("failed COMMIT published journal events: %+v %v", events, err)
	}
	disarm()
	completed, err := runner.Resume(ctx, after.Run.ID, after.Run.Revision)
	if err != nil || calls != 1 || completed.Run.Status != kernel.RunStatusCompleted {
		t.Fatalf("retry after rollback failed: run=%+v calls=%d err=%v", completed.Run, calls, err)
	}
	effect, err := runtime.LoadEffect(ctx, store.effect.ID)
	if err != nil || effect.Phase != kernel.EffectConsumed || len(effect.Outcome) == 0 || !reflect.DeepEqual(effect.Input, store.effect.Input) {
		t.Fatalf("retry changed original operation: %+v %v", effect, err)
	}
}
