package harness

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func interactionEffectInput(interaction Interaction, invocation Invocation) (json.RawMessage, error) {
	return json.Marshal(struct {
		InteractionID string
		Attempt       childAttemptBinding
		Application   *HostRef
		Response      json.RawMessage
	}{interaction.ID, invocationAttempt(invocation), interaction.ApplicationRef, interaction.Response})
}

func (runner *Runner) readInteractionResponse(ctx context.Context, interaction Interaction, owner Invocation) (bool, error) {
	if interaction.InvocationID != owner.ID || interaction.TurnID != owner.TurnID || interaction.ID != interactionID(owner, interaction.Key) {
		return false, ErrConflict
	}
	input, err := interactionEffectInput(interaction, owner)
	if err != nil {
		return false, err
	}
	effect, err := runner.agent.LoadExternalInput(ctx, owner.ExecutionRefID, interaction.ID, input)
	if errors.Is(err, kernel.ErrNotFound) {
		return false, nil
	}
	if err != nil || effect.Phase != kernel.EffectConsumed {
		return false, err
	}
	var result InteractionResponseResult
	return json.Unmarshal(effect.Outcome, &result) == nil && validInvocationOutputRefs(result.OutputRefs), nil
}

func (runner *Runner) requireVerifiedInteractionResponses(ctx context.Context, turnID, invocationID string) error {
	pending, err := runner.resolvedInteractionClaimPending(ctx, turnID, invocationID)
	if err != nil {
		return err
	}
	if pending {
		return ErrInteractionOutcomeUnknown
	}
	return nil
}
