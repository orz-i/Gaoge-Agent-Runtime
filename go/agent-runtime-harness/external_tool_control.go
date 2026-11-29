package harness

import (
	"context"
	"errors"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

// VerifyExternalToolControlScope checks the original pending operation and
// the Host-authorized target in the frozen delegation chain.
// The external owner must separately bind its own ControlID and operation receipt.
func (r *Runner) VerifyExternalToolControlScope(ctx context.Context, turnID, targetRunID string, c agent.ExternalToolControl) error {
	if r == nil || ctx == nil || r.runtime == nil || r.store == nil || targetRunID == "" || c.ControlID == "" {
		return ErrInvalidRequest
	}
	turn, err := r.store.GetTurn(ctx, turnID)
	if err != nil {
		return err
	}
	root, err := loadTopLevelInvocation(ctx, r.store, turn.ID)
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for id := c.RunID; id != ""; {
		if seen[id] {
			return ErrConflict
		}
		seen[id] = true
		owner, err := r.store.GetInvocationByExecutionRefID(ctx, id)
		if err != nil || owner.TurnID != turn.ID || owner.ExecutionRefID != id {
			return errors.Join(ErrConflict, err)
		}
		s, err := r.runtime.Load(ctx, id)
		if err != nil || s.Run.Actor != c.Actor || s.Run.Kind != agent.RunKind || s.Run.ParentRunID != "" {
			return errors.Join(ErrConflict, err)
		}
		if id == c.RunID {
			if err := r.agent.VerifyExternalToolControlWait(ctx, s.Run.Revision, c); err != nil {
				return err
			}
		}
		if owner.ID == root.ID {
			if validateRootRuntimeOwnership(root, s) != nil || !seen[targetRunID] || id == c.RunID && c.ParentRunID != "" {
				return ErrConflict
			}
			return nil
		}
		parentID, err := r.externalToolDelegationParent(ctx, owner, s)
		if err != nil || id == c.RunID && parentID != c.ParentRunID {
			return errors.Join(ErrConflict, err)
		}
		id = parentID
	}
	return ErrConflict
}

func (r *Runner) externalToolDelegationParent(ctx context.Context, owner Invocation, s kernel.Snapshot) (string, error) {
	coordinator := r.handoffs
	original := r.agent
	if coordinator == nil || r.relationReader == nil || !isHandoffDelegationInvocation(owner) {
		return "", ErrRuntimeCancellationUnverified
	}
	d, parent, err := r.localHandoffCancellationAuthority(ctx, owner, s)
	if err != nil || d.Remote || original == nil || coordinator.LocalAgent(r.runtime) != original {
		return "", errors.Join(ErrRuntimeCancellationUnverified, err)
	}
	relation, err := r.relationReader.GetByChild(ctx, s.Run.ID)
	if err != nil || relation.Kind != runrelation.KindDelegation || relation.ParentRunID != parent.ID || relation.ChildRunID != s.Run.ID || relation.OwnerNodeID != d.ID {
		return "", errors.Join(ErrConflict, err)
	}
	return parent.ID, nil
}
