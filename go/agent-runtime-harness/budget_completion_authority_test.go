package harness

import (
	"context"

	"errors"
	"strings"
	"testing"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

type namedBudgetReceiptModel struct {
	*rejectedReceiptModel
	physical   model.Request
	meterCalls int
}

func (m *namedBudgetReceiptModel) Generate(ctx context.Context, r model.Request) (model.Response, error) {
	m.physical = model.CloneRequest(r)
	return m.rejectedReceiptModel.Generate(ctx, r)
}
func (m *namedBudgetReceiptModel) PlanTokenAdmission(context.Context, model.Request) (model.TokenAdmission, error) {
	m.meterCalls++
	return model.TokenAdmission{InputUpperBound: 100, MaxOutputTokens: 48}, nil
}

func (*namedBudgetReceiptModel) ProviderName() string { return "audit" }
func (*namedBudgetReceiptModel) BindingFingerprintForRequest(model.Request) string {
	return strings.Repeat("a", 64)
}
func TestNamedBudgetCompletionReplayDoesNotRedispatchProvider(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		t.Run(map[bool]string{false: "rejected", true: "successful"}[accepted], func(t *testing.T) {
			_, fixtureAuthority, request := hostedBudgetFixture(t, budget.Limits{MaxLLMCalls: 1, MaxInputTokens: 1000, MaxOutputTokens: 64})
			base := memory.NewStore()
			faults := &receiptFaultStore{Store: base}
			client := &namedBudgetReceiptModel{rejectedReceiptModel: &rejectedReceiptModel{accepted: accepted, code: "model.post_generation_failed"}}
			var shared *BudgetAuthority
			now := time.Now().UTC()
			makeRunner := func(backing kernel.Store, at time.Time) (*kernel.Runtime, *agent.Runner) {
				rt, err := kernel.New(kernel.Dependencies{Store: backing, Clock: durabilityTestClock{now: at}})
				if err != nil {
					t.Fatal(err)
				}
				shared = bindHostedBudgetAuthority(t, rt, fixtureAuthority, client)
				runner, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: client, ModelOutcomeVerifier: client, Clock: durabilityTestClock{now: at}, BoundedBudget: mustBudgetAdapter(t, shared)})
				if err != nil {
					t.Fatal(err)
				}
				return rt, runner
			}
			runtime, first := makeRunner(faults, now)
			_, err := first.StartRun(t.Context(), agent.StartRequest{ID: request.RunID, Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "owner"}, Thread: kernel.ThreadRef{Kind: "test", ID: "named-replay"}, Goal: "finish", MaxModelOutputTokens: 128, Limits: budget.Limits{MaxLLMCalls: 1}})
			if err == nil {
				t.Fatal("fault not injected")
			}
			rt, restarted := makeRunner(base, now.Add(3*time.Minute))
			pending, err := rt.Load(t.Context(), request.RunID)
			if err != nil {
				t.Fatal(err)
			}
			fact, err := rt.LoadEffect(t.Context(), pending.Run.Frontier)
			if err != nil || fact.Phase != kernel.EffectPending || len(fact.Outcome) != 0 {
				t.Fatalf("lost receipt write fabricated an outcome: %+v %v", fact, err)
			}
			ledgerBefore, err := runtime.BudgetStore().LoadBudget(t.Context(), "hosted-budget-turn")
			if err != nil {
				t.Fatal(err)
			}
			pendingView, err := agent.ViewState(pending)
			if err != nil {
				t.Fatal(err)
			}
			inv := pendingView.ModelInvocations[0]
			hash, err := model.PhysicalRequestHash(client.physical)
			if err != nil || inv.SamplingPlan == nil || inv.Request.MaxOutputTokens != 128 || client.physical.MaxOutputTokens != 48 || inv.SamplingPlan.RequestHash != hash || ledgerBefore.Reservations["model:"+inv.ID].PhysicalRequestHash != hash {
				t.Fatalf("missing frozen receipt identity: %+v", inv)
			}
			if _, err := client.VerifyModelOutcome(t.Context(), inv.Request); !errors.Is(err, ErrConflict) {
				t.Fatalf("logical receipt query accepted: %v", err)
			}
			if res := ledgerBefore.Reservations["model:"+inv.ID]; res.Status != budget.ReservationHeld || !res.Dispatched || ledgerBefore.View("").Usage.LLMCalls != 0 {
				t.Fatal("pre-commit receipt split", res)
			}
			if _, err = agent.ReadModelResponse(t.Context(), rt, inv); !errors.Is(err, agent.ErrModelOutcomeUnknown) {
				t.Fatal("pending original effect supplied a response", err)
			}
			recovered, err := client.VerifyModelOutcome(t.Context(), client.physical)
			if recovered.ResponseID != "known-completion" || (err == nil) != accepted || (!accepted && !model.IsResponseRejectedError(err)) {
				t.Fatalf("wrong physical receipt: %+v %v", recovered, err)
			}
			meterCalls := client.meterCalls
			final, callErr := restarted.Resume(t.Context(), pending.Run.ID, pending.Run.Revision)
			assertNativeReceiptConsumed(t, rt, pending, final)
			if (callErr == nil) != accepted || (final.Run.Status == kernel.RunStatusCompleted) != accepted {
				t.Fatalf("recovered wrong terminal outcome: %+v %v", final.Run, callErr)
			}
			view, _ := agent.ViewState(final)
			if (view.ModelInvocations[0].ErrorCode == "") != accepted || view.ModelInvocations[0].Provider != "audit" || view.ModelInvocations[0].BindingFingerprint != strings.Repeat("a", 64) || client.calls != 1 || client.meterCalls != meterCalls {
				t.Fatalf("named receipt source/outcome lost: %+v calls=%d", view.ModelInvocations, client.calls)
			}
			ledger, err := runtime.BudgetStore().LoadBudget(t.Context(), "hosted-budget-turn")
			if err != nil || ledger.Reservations["model:"+inv.ID].Status != budget.ReservationSettled || ledger.View("").Usage.TotalTokens != 30 || ledger.View("").UnknownUsage {
				t.Fatalf("replay bill changed: %+v %v", ledger, err)
			}

		})
	}
}
