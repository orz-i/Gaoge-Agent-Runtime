package agent

import (
	"context"
	"errors"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

// ModelOutcomeVerifier is a construction-time trusted, read-only lookup of an
// exact previously dispatched physical SDK request's settled receipt. It must not reserve,
// generate, retry, project another effect, or infer completion from TTL.
type ModelOutcomeVerifier interface {
	VerifyModelOutcome(context.Context, model.Request) (model.Response, error)
}
type ModelOutcomeVerifierFunc func(context.Context, model.Request) (model.Response, error)

func (f ModelOutcomeVerifierFunc) VerifyModelOutcome(ctx context.Context, r model.Request) (model.Response, error) {
	return f(ctx, r)
}

func (runner *Runner) ReconcileModelOutcome(ctx context.Context, runID string, revision uint64) (kernel.Snapshot, error) {
	if runner == nil || ctx == nil || runID == "" || revision == 0 {
		return kernel.Snapshot{}, ErrModelOutcomeUnknown
	}
	snapshot, state, err := runner.loadState(ctx, runID)
	if err != nil {
		return snapshot, err
	}
	if snapshot.Run.Revision != revision {
		return snapshot, kernel.ErrConflict
	}
	if snapshot.Run.Status != kernel.RunStatusRunning {
		return snapshot, ErrModelOutcomeUnknown
	}
	active, ok := activeModelInvocation(state)
	if !ok || active.DispatchAttempt == 0 {
		return snapshot, ErrModelOutcomeUnknown
	}
	inv := *active
	// The verifier only sees the exact committed physical request. A missing
	// plan after dispatch is not evidence that logical and physical were equal.
	if inv.SamplingPlan == nil || !inv.SamplingPlan.valid(inv.Request) || inv.SamplingPlan.LedgerID != snapshot.Run.BudgetScopeID {
		return snapshot, ErrModelOutcomeUnknown
	}
	if inv.Status == ModelInvocationCompleted {
		original, err := runner.originalModelReceipt(ctx, snapshot.Run.ID, inv)
		if err != nil {
			return snapshot, err
		}
		return snapshot, runner.requireSettledModelQualification(ctx, inv, original)
	}
	if !matchesFrozenProviderBinding(runner.model, inv) {
		return snapshot, ErrProviderBindingMismatch
	}
	effect, err := runner.originalModelEffect(ctx, snapshot.Run.ID, inv)
	if err != nil || effect.Phase != kernel.EffectPending || runner.modelOutcomeVerifier == nil {
		return snapshot, errors.Join(ErrModelOutcomeUnknown, err)
	}
	if inv.SamplingPlan.LedgerID != "" {
		res, loadErr := runner.originalModelReservation(ctx, inv)
		if loadErr != nil {
			return snapshot, errors.Join(ErrModelOutcomeUnknown, loadErr)
		}
		if res.Status != budget.ReservationHeld {
			return snapshot, errors.Join(ErrModelOutcomeUnknown, budget.ErrLedgerConflict)
		}
	}
	request := inv.SamplingPlan.request(inv.Request)
	response, receiptErr := runner.modelOutcomeVerifier.VerifyModelOutcome(ctx, request)
	var ledgerMutation *budget.LedgerMutation
	if a := runner.modelBudget(inv.SamplingPlan); a != nil {
		if _, _, err = runner.qualifiedRecoveredModelReceipt(state, inv, response, receiptErr); err != nil {
			return snapshot, err
		}
		ledgerMutation, response, receiptErr, err = a.planModelReceipt(ctx, inv, response, receiptErr)
		if err != nil {
			return snapshot, errors.Join(ErrModelOutcomeUnknown, err)
		}
	}
	inv, response, err = runner.qualifiedRecoveredModelReceipt(state, inv, response, receiptErr)
	if err != nil {
		return snapshot, err
	}
	if !replaceLastModelInvocation(&state, inv) {
		return snapshot, ErrInvalidModelResponse
	}
	encoded, err := encodeState(state)
	if err != nil {
		return snapshot, err
	}
	mutation := kernel.Mutation{Ledger: ledgerMutation, Status: kernel.RunStatusRunning, State: encoded, Checkpoint: snapshot.Checkpoint,
		Events: []kernel.EventDraft{{Type: "agent.model_invocation.completed", Message: inv.ID, Wakeup: true}}}
	repaired, err := runner.recordModelReceipt(ctx, snapshot, mutation, inv, response)
	if err != nil {
		return snapshot, errors.Join(ErrModelOutcomeUnknown, err)
	}
	return repaired, nil
}

// Qualify the original physical receipt before planning its native commit.
func (runner *Runner) qualifiedRecoveredModelReceipt(state runState, inv ModelInvocation, response model.Response, receiptErr error) (ModelInvocation, model.Response, error) {
	authority := modelCompletionAuthority{named: inv.Provider != "" && inv.BindingFingerprint != "", request: model.CloneRequest(inv.Request), plan: inv.SamplingPlan, duplicate: func(id string) bool { return duplicatePhysicalProviderResponseID(state, inv, id) }}
	response, receiptErr = authority.replay(inv.SamplingPlan.request(inv.Request), response, receiptErr)
	response, receiptErr = authority.validate(response, receiptErr)
	rejected := model.IsResponseRejectedError(receiptErr) && response.Usage != nil && model.ValidUsage(response.Usage)
	if receiptErr != nil && !rejected {
		return ModelInvocation{}, model.Response{}, errors.Join(ErrModelOutcomeUnknown, receiptErr)
	}
	if !rejected && !model.ValidResponse(response) {
		return ModelInvocation{}, model.Response{}, errors.Join(ErrModelOutcomeUnknown, ErrInvalidModelResponse)
	}
	response = completeModelInvocation(&inv, response, receiptErr, rejected, runner.clock.Now().UTC())
	inv.OutcomeErrorCode, inv.OutcomeErrorDetail = "", ""
	if !validModelInvocationReceipt(inv, response) {
		return ModelInvocation{}, model.Response{}, ErrInvalidModelResponse
	}
	return inv, response, nil
}

// Read the original reservation bound to the admitted physical request.
func (runner *Runner) originalModelReservation(ctx context.Context, inv ModelInvocation) (budget.Reservation, error) {
	plan := inv.SamplingPlan
	if plan == nil || plan.LedgerID == "" || !plan.valid(inv.Request) || runner.boundedBudget == nil {
		return budget.Reservation{}, ErrInvalidRequest
	}
	expected, err := plan.reservation(inv.Request)
	if err != nil {
		return budget.Reservation{}, err
	}
	ledger, err := runner.boundedBudget.bindReceiptScope(ctx, inv.RunID, plan.LedgerID)
	if err != nil {
		return budget.Reservation{}, err
	}
	actual, exists := ledger.Reservations[expected.ID]
	if ledger.ID != plan.LedgerID || !exists || actual.ID != expected.ID ||
		actual.RunID != expected.RunID || actual.RequestHash != expected.RequestHash ||
		actual.PhysicalRequestHash != expected.PhysicalRequestHash || actual.Requested != expected.Requested ||
		!actual.Dispatched || (actual.Status != budget.ReservationHeld && actual.Status != budget.ReservationSettled) {
		return budget.Reservation{}, budget.ErrLedgerConflict
	}
	if _, exists := ledger.Runs[expected.RunID]; !exists {
		return budget.Reservation{}, budget.ErrLedgerConflict
	}
	return actual, nil
}

// Check that the original Effect was qualified by the same accounting commit.
func (runner *Runner) requireSettledModelQualification(ctx context.Context, inv ModelInvocation, original model.Response) error {
	if inv.Status != ModelInvocationCompleted || inv.SamplingPlan == nil || inv.SamplingPlan.LedgerID == "" {
		return nil
	}
	res, err := runner.originalModelReservation(ctx, inv)
	if err != nil {
		return errors.Join(ErrModelOutcomeUnknown, err)
	}
	if res.Status != budget.ReservationSettled {
		return errors.Join(ErrModelOutcomeUnknown, budget.ErrWaiting)
	}
	qualified, err := budget.QualifyModelSettlement(res, original)
	if err != nil && !model.IsResponseRejectedError(err) {
		return errors.Join(ErrModelOutcomeUnknown, err)
	}
	code := ""
	if err != nil {
		code = model.ClassifiedErrorCode(err)
		if code == "" {
			code = rejectedModelResponseCode
		}
	}
	if inv.ErrorCode != code || (code != "" && !samePersistedModelResponse(original, qualified)) {
		return errors.Join(ErrModelOutcomeUnknown, ErrInvalidModelResponse)
	}
	return nil
}

// Compare the same lossless original response identity used by the receipt codec.
func samePersistedModelResponse(left, right model.Response) bool {
	a, ae := model.ResponseEvidenceHash(left)
	b, be := model.ResponseEvidenceHash(right)
	return ae == nil && be == nil && a == b
}
