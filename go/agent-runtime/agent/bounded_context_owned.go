package agent

import (
	"context"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

func validBoundedContextComposition(d Dependencies) bool {
	a := d.BoundedContext
	return a == nil || a.manager != nil && a.ports != nil && d.PrepareModelRequest == nil &&
		(d.ContextSummary == nil || d.ContextSummary.bounded == a)
}

// A private, source-bound preparation rejection is not a provider
// classification. Host callbacks cannot certify shared ledger exhaustion.
type provenCandidateRejection struct {
	runID    string
	revision uint64
	code     string
	cause    error
}

func (e provenCandidateRejection) Error() string { return e.cause.Error() }
func (e provenCandidateRejection) Unwrap() error { return e.cause }

func (r *Runner) prepareBoundedContext(ctx context.Context, source kernel.Snapshot, request model.Request) (model.Request, error) {
	a := r.boundedContext
	var rejected candidateRejection
	prepared, err := a.prepare(ctx, model.CloneRequest(request), &rejected)
	if err == nil && !validPreparedModelRequest(request, prepared) {
		return model.Request{}, ErrInvalidRequest
	}
	if rejected.cause != nil {
		if rejected.Code == "context.input_budget_exceeded" {
			err = model.NewClassifiedError(rejected.cause, rejected.Code)
		} else {
			err = provenCandidateRejection{runID: source.Run.ID, revision: source.Run.Revision,
				code: rejected.Code, cause: rejected.cause}
		}
	}
	return model.CloneRequest(prepared), err
}
