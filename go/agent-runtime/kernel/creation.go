package kernel

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
)

// A rejected creation identity is permanent. It does not manufacture a Run,
// event, Lease or authority to replay an unknown effect.
var (
	ErrCreationCancelled = errors.New("kernel Run creation cancelled")
	ErrCreationFailed    = errors.New("kernel Run creation failed before admission")
)

// CreationOwner is the frozen host binding selected by Harness, not an authorization
// from the current caller. Standalone kernel callers without original evidence leave it zero.
type CreationOwner struct {
	Actor                                                                     ActorRef
	SessionID, TurnID, HostThreadKind, HostThreadID, HostTurnKind, HostTurnID string
}

func (o CreationOwner) Valid() bool {
	if !validActor(o.Actor) {
		return false
	}
	for _, s := range []string{o.Actor.ActorID, o.Actor.TenantID, o.SessionID, o.TurnID, o.HostThreadKind, o.HostThreadID, o.HostTurnKind, o.HostTurnID} {
		if s == "" || strings.TrimSpace(s) != s || !utf8.ValidString(s) {
			return false
		}
	}
	return true
}

// RunCreationDecision records the single negative decision under the same
// native identity key as Create. Status describes the decision, not a Run.
type RunCreationDecision struct {
	Owner              CreationOwner `json:",omitzero"`
	RunID              string
	RetryOf            string `json:",omitempty"`
	LogicalParentRunID string
	OriginFingerprint  string
	Status             RunStatus
	Reason             string
	Budget             budget.RunEnrollment
}

func (c RunCreationDecision) Valid() bool {
	if c.Owner != (CreationOwner{}) && (!c.Owner.Valid() || c.Budget.ScopeID != "" && c.Budget.ScopeID != c.Owner.TurnID) {
		return false
	}

	if c.LogicalParentRunID != "" {
		digest, e := hex.DecodeString(c.OriginFingerprint)
		if strings.TrimSpace(c.LogicalParentRunID) != c.LogicalParentRunID || c.LogicalParentRunID == c.RunID ||
			e != nil || len(digest) != 32 || hex.EncodeToString(digest) != c.OriginFingerprint {
			return false
		}
	} else if c.OriginFingerprint != "" {
		return false
	}
	return c.RunID != "" && strings.TrimSpace(c.RunID) == c.RunID && utf8.ValidString(c.RunID) &&
		validCreationRetry(c.RunID, c.RetryOf, c.LogicalParentRunID == "", &c.Budget) &&
		(c.Status == RunStatusCancelled || c.Status == RunStatusFailed && c.Reason != "") &&
		strings.TrimSpace(c.Reason) == c.Reason && utf8.ValidString(c.Reason) &&
		(c.Budget == (budget.RunEnrollment{}) || (c.Budget.Valid(c.RunID) && c.Budget.Binding.ParentRunID == c.LogicalParentRunID))
}

func (c RunCreationDecision) MatchesSelection(q RunCreationDecision) bool {
	return c.Valid() && q.Valid() && c.RunID == q.RunID && c.Owner == q.Owner && c.RetryOf == q.RetryOf &&
		c.LogicalParentRunID == q.LogicalParentRunID && c.OriginFingerprint == q.OriginFingerprint && c.Budget == q.Budget
}

func (c RunCreationDecision) Rejection() error {
	if c.Status == RunStatusCancelled {
		return ErrCreationCancelled
	}
	return ErrCreationFailed
}

// An empty payload denotes the positive Create identity; competing negative
// decisions return the original outcome, never replace its status or reason.
func DecodeCreationDecision(runID, payload string) (RunCreationDecision, error) {
	var c RunCreationDecision
	if payload == "" {
		return c, ErrAlreadyExists
	}
	if json.Unmarshal([]byte(payload), &c) != nil || !c.Valid() || c.RunID != runID {
		return RunCreationDecision{}, ErrConflict
	}
	return c, nil
}

func (r *Runtime) DecideBeforeCreate(ctx context.Context, c RunCreationDecision) (RunCreationDecision, error) {
	if r == nil || ctx == nil || r.execution != nil || !c.Valid() {
		return RunCreationDecision{}, ErrInvalidInput
	}
	return r.store.DecideBeforeCreate(ctx, c)
}

func (r *Runtime) LoadCreationDecision(ctx context.Context, id string) (RunCreationDecision, error) {
	if r == nil || ctx == nil || strings.TrimSpace(id) != id || id == "" {
		return RunCreationDecision{}, ErrInvalidInput
	}
	return r.store.LoadCreationDecision(ctx, id)
}

func validCreationRetry(runID, retryOf string, root bool, enrollment *budget.RunEnrollment) bool {
	return (retryOf == "" || (root && retryOf != runID && strings.TrimSpace(retryOf) == retryOf && utf8.ValidString(retryOf))) &&
		(enrollment == nil || enrollment.ScopeID == "" || enrollment.Retry.OriginalRunID == retryOf)
}

// ValidateCreationRetry checks the predecessor in the same transaction as Create
// or DecideBeforeCreate. Only a terminal root Run or its negative creation
// decision can authorize a selected Retry.
func ValidateCreationRetry(ctx context.Context, runID, retryOf string, root bool, e *budget.RunEnrollment,
	load func(context.Context, string) (Snapshot, error), decision func(context.Context, string) (RunCreationDecision, error),
) error {
	if !validCreationRetry(runID, retryOf, root, e) {
		return ErrInvalidInput
	}
	if retryOf == "" {
		return nil
	}
	var enrollment budget.RunEnrollment
	conflict := ErrConflict
	if e != nil && e.ScopeID != "" {
		enrollment, conflict = *e, budget.ErrLedgerConflict
	}
	s, err := load(ctx, retryOf)
	if err == nil {
		if s.Run.ID != retryOf || s.Run.Kind != "agent" || s.Run.BudgetScopeID != enrollment.ScopeID ||
			RunParentID(s.Run) != "" || (s.Run.Status != RunStatusFailed && s.Run.Status != RunStatusCancelled) {
			return conflict
		}
		return nil
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	c, err := decision(ctx, retryOf)
	if err != nil {
		return errors.Join(conflict, err)
	}
	p := c.Budget
	retry := enrollment.Retry
	if !c.Valid() || c.RunID != retryOf || c.LogicalParentRunID != "" || p.ScopeID != enrollment.ScopeID ||
		p.Limits != enrollment.Limits || p.Binding != enrollment.Binding ||
		(retry.Attempt == 2 && p.Retry != (budget.RootRetryGrant{})) ||
		(retry.Attempt > 2 && (p.Retry.Attempt != retry.Attempt-1 || p.Retry.InvocationID != retry.InvocationID || !p.Retry.Active)) {
		return conflict
	}
	return nil
}
