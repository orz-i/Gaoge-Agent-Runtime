package memory_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/conformance"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

func TestNativeEffectConformance(t *testing.T) {
	conformance.RunNativeEffectSuite(t, func(t *testing.T) (kernel.Store, func() kernel.Store) {
		store := memory.NewStore()
		return store, func() kernel.Store { return store }
	})
}

type expiryNativeModel func(context.Context, model.Request) (model.Response, error)

func (f expiryNativeModel) Generate(ctx context.Context, req model.Request) (model.Response, error) {
	return f(ctx, req)
}

type nativeClock struct {
	mu  sync.Mutex
	now time.Time
}

type missingNativeEffect struct {
	kernel.Store
	id string
}

func (s missingNativeEffect) LoadEffect(ctx context.Context, id string) (kernel.Effect, error) {
	if id == s.id {
		return kernel.Effect{}, kernel.ErrNotFound
	}
	return s.Store.LoadEffect(ctx, id)
}

func (c *nativeClock) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *nativeClock) advance(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

func TestNativeOriginalReceiptSurvivesExpiredComputationLease(t *testing.T) {
	clock := &nativeClock{now: time.Now().UTC()}
	store := memory.NewStoreWithExecutionClock(clock)
	rt, e := kernel.New(kernel.Dependencies{Store: store, Clock: clock})
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	r, e := agent.NewRunner(agent.Dependencies{Runtime: rt, Clock: clock, Model: expiryNativeModel(func(context.Context, model.Request) (model.Response, error) {
		calls++
		clock.advance(25 * time.Hour)
		return model.Response{Content: "original after expiry", ResponseID: "original-expired-lease"}, nil
	})})
	if e != nil {
		t.Fatal(e)
	}
	_, startErr := r.StartRun(t.Context(), agent.StartRequest{MaxModelOutputTokens: 128, ID: "expired-original", Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}, Thread: kernel.ThreadRef{Kind: "test", ID: "thread"}, Goal: "native operation"})
	if startErr == nil {
		t.Fatal("expired computation lease continued executing")
	}
	s, e := rt.Load(t.Context(), "expired-original")
	if e != nil {
		t.Fatal(e)
	}
	view, e := agent.ViewState(s)
	if e != nil {
		t.Fatal(e)
	}
	effect, e := store.LoadEffect(t.Context(), view.ModelInvocations[0].ID)
	if e != nil || effect.Phase != kernel.EffectRecorded {
		t.Fatalf("original result lost after expiry: %+v %v", effect, e)
	}
	blockedRuntime, e := kernel.New(kernel.Dependencies{Store: missingNativeEffect{Store: store, id: effect.ID}, Clock: clock})
	if e != nil {
		t.Fatal(e)
	}
	blocked, e := agent.NewRunner(agent.Dependencies{Runtime: blockedRuntime, Clock: clock, Model: expiryNativeModel(func(context.Context, model.Request) (model.Response, error) {
		t.Error("missing original receipt triggered another model call")
		return model.Response{}, errors.New("forbidden")
	})})
	if e != nil {
		t.Fatal(e)
	}
	if unchanged, e := blocked.Resume(t.Context(), s.Run.ID, s.Run.Revision); !errors.Is(e, agent.ErrModelOutcomeUnknown) ||
		unchanged.Run.Revision != s.Run.Revision {
		t.Fatalf("Run projection supplied a missing receipt: %+v %v", unchanged.Run, e)
	}
	fresh, e := agent.NewRunner(agent.Dependencies{Runtime: rt, Clock: clock, Model: expiryNativeModel(func(context.Context, model.Request) (model.Response, error) {
		t.Error("original result replayed")
		return model.Response{}, errors.New("forbidden")
	})})
	if e != nil {
		t.Fatal(e)
	}
	done, e := fresh.Resume(t.Context(), s.Run.ID, s.Run.Revision)
	if e != nil || done.Run.Status != kernel.RunStatusCompleted || calls != 1 {
		t.Fatalf("done=%+v calls=%d err=%v", done.Run, calls, e)
	}
}
