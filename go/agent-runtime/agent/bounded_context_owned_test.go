package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	runtimecontext "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/context"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

type forgedContextRejection struct{ pressureTestPorts }

func (forgedContextRejection) Plan(context.Context, model.Request) (BoundedContextPlan, error) {
	return BoundedContextPlan{}, &BoundedContextBudgetError{}
}

type passThroughContextPorts struct {
	pressureTestPorts
	fail bool
}

func (p passThroughContextPorts) Plan(_ context.Context, request model.Request) (BoundedContextPlan, error) {
	if p.fail {
		return BoundedContextPlan{}, errors.New("uncertain preparation")
	}
	return BoundedContextPlan{Request: request}, nil
}

func TestBoundedContextRejectionRequiresConcretePreparation(t *testing.T) {
	for _, tc := range []struct {
		name               string
		ports              BoundedContextPorts
		text               string
		complete, rejected bool
	}{
		{"prepared", passThroughContextPorts{}, "hello", true, false},
		{"hard rejection", pressureTestPorts{}, strings.Repeat("B", 512), true, true},
		{"forged port rejection", forgedContextRejection{}, "hello", false, true},
		{"unknown port failure", passThroughContextPorts{fail: true}, "hello", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := NewBoundedContextAdapter(runtimecontext.NewManager(runtimecontext.Dependencies{}), tc.ports)
			if err != nil {
				t.Fatal(err)
			}
			runner := &Runner{boundedContext: a}
			request := model.CloneRequest(model.Request{RunID: "run", Model: "openai/example", Messages: []model.Message{{Role: model.RoleUser, Content: model.TextParts(tc.text)}}})
			_, err = runner.prepareBoundedContext(t.Context(), kernel.Snapshot{}, request)
			if (model.ClassifiedErrorCode(err) == "context.input_budget_exceeded") != (tc.complete && tc.rejected) ||
				errors.Is(err, runtimecontext.ErrBudgetExceeded) != tc.rejected || (err == nil) != (tc.complete && !tc.rejected) {
				t.Fatalf("incorrect context admission: %v", err)
			}
		})
	}
}

func TestOwnedBoundedContextCompositionExcludesOtherPreparers(t *testing.T) {
	a, _ := NewBoundedContextAdapter(runtimecontext.NewManager(runtimecontext.Dependencies{}), passThroughContextPorts{})
	d := Dependencies{BoundedContext: a}
	if !validBoundedContextComposition(d) {
		t.Fatal("valid concrete adapter rejected")
	}
	d.PrepareModelRequest = func(ctx context.Context, req model.Request) (model.Request, error) { return a.prepare(ctx, req, nil) }
	if validBoundedContextComposition(d) {
		t.Fatal("generic callback was trusted")
	}
}
