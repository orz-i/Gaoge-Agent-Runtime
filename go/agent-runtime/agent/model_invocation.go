package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// ModelInvocationStatus is the durable lifecycle of one logical Agent model
// call. Provider delivery may repeat, but only one completed receipt may be
// consumed into Agent state.
type ModelInvocationStatus string

const (
	ModelInvocationPending   ModelInvocationStatus = "pending"
	ModelInvocationCompleted ModelInvocationStatus = "completed"
	ModelInvocationConsumed  ModelInvocationStatus = "consumed"
)

const rejectedModelResponseCode = "agent.model_response_rejected"

// ModelInvocation is the Run's logical model step and transcript projection.
// ErrorCode marks a known completed but unusable response; its usage is still
// consumed exactly once, without executing any local Tools from that response.
type ModelInvocation struct {
	ID             string                 `json:"id"`
	RunID          string                 `json:"runID"`
	SourceRevision uint64                 `json:"sourceRevision"`
	RequestHash    string                 `json:"requestHash"`
	Purpose        string                 `json:"purpose,omitempty"`
	ContextSummary *ContextSummaryBinding `json:"contextSummary,omitempty"`
	// SummaryTargetHash records the installed state, never a second receipt.
	SummaryTargetHash string `json:"summaryTargetHash,omitempty"`
	// CatalogFingerprints bind each model-visible Tool to its original Catalog
	// definition. Request.Tools may have a narrower Host projection, but replay
	// still rejects Catalog changes. Entry order matches Request.Tools.
	CatalogFingerprints []string `json:"catalogFingerprints,omitempty"`
	Provider            string   `json:"provider,omitempty"`
	// BindingFingerprint freezes the effective named Provider binding without
	// persisting endpoint addresses or credentials. Unnamed local Model clients
	// are not identified as external Provider bindings.
	BindingFingerprint string                `json:"bindingFingerprint,omitempty"`
	Model              string                `json:"model,omitempty"`
	Status             ModelInvocationStatus `json:"status"`
	Request            model.Request         `json:"request,omitzero"`
	SamplingPlan       *SamplingPlan         `json:"samplingPlan,omitempty"`
	ProviderResponseID string                `json:"providerResponseID,omitempty"`
	HasOutputItems     bool                  `json:"hasOutputItems,omitempty"` // The original response contains an artifact or Hosted Tool call.

	ErrorCode          string `json:"errorCode,omitempty"`
	OutcomeErrorCode   string `json:"outcomeErrorCode,omitempty"`
	OutcomeErrorDetail string `json:"outcomeErrorDetail,omitempty"`
	DispatchAttempt    uint32 `json:"dispatchAttempt,omitempty"`
	ExecutionAttempt   uint32 `json:"executionAttempt,omitempty"`
	// RetryAfter gates retryable failures known to precede physical admission.
	RetryAfter  *time.Time `json:"retryAfter,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	CompletedAt *time.Time `json:"completedAt,omitempty"`
	ConsumedAt  *time.Time `json:"consumedAt,omitempty"`
}

func newInvocation(
	run kernel.Run, request model.Request, catalogFingerprints []string,
	provider, bindingFingerprint, purpose string, summary *ContextSummaryBinding, now time.Time,
) (ModelInvocation, error) {
	if err := model.ValidateRequestBinding(request); err != nil {
		return ModelInvocation{}, errors.Join(ErrInvalidRequest, err)
	}
	plannedID := request.InvocationID
	request.InvocationID = ""
	hash, err := modelInvocationRequestHash(request, catalogFingerprints, provider, bindingFingerprint, purpose, summary)
	if err != nil {
		return ModelInvocation{}, err
	}
	idSource := run.ID + "\x00" + strconv.FormatUint(run.Revision, 10) + "\x00" + hash
	idDigest := sha256.Sum256([]byte(idSource))
	id := "modelinv_" + hex.EncodeToString(idDigest[:16])
	if plannedID != "" && plannedID != id {
		return ModelInvocation{}, ErrInvalidRequest
	}
	request.InvocationID = id
	result := ModelInvocation{
		ID: id, RunID: run.ID, SourceRevision: run.Revision, RequestHash: hash,
		Purpose: purpose, ContextSummary: cloneContextSummaryBinding(summary),
		Provider: strings.TrimSpace(provider), BindingFingerprint: bindingFingerprint,
		Model: strings.TrimSpace(request.Model), Status: ModelInvocationPending, Request: model.CloneRequest(request),
		CatalogFingerprints: append([]string(nil), catalogFingerprints...), CreatedAt: now.UTC(),
	}
	if !validContextSummaryInvocation(result) {
		return ModelInvocation{}, ErrInvalidRequest
	}
	return result, nil
}

func modelRequestHash(request model.Request, fingerprints []string, provider, bindingFingerprint string) (string, error) {
	return modelInvocationRequestHash(request, fingerprints, provider, bindingFingerprint, "", nil)
}

func modelInvocationRequestHash(request model.Request, fingerprints []string, provider, bindingFingerprint, purpose string, summary *ContextSummaryBinding) (string, error) {
	if err := model.ValidateRequestBinding(request); err != nil {
		return "", errors.Join(ErrInvalidRequest, err)
	}
	request.InvocationID = ""
	proof, err := jsoncontract.SealOpaque("agent-model-intent-opaque-v2", struct {
		Request             model.Request          `json:"request"`
		CatalogFingerprints []string               `json:"catalogFingerprints"`
		Provider            string                 `json:"provider"`
		BindingFingerprint  string                 `json:"bindingFingerprint"`
		Purpose             string                 `json:"purpose,omitempty"`
		ContextSummary      *ContextSummaryBinding `json:"contextSummary,omitempty"`
	}{Request: model.CloneRequest(request), CatalogFingerprints: fingerprints,
		Provider: provider, BindingFingerprint: bindingFingerprint, Purpose: purpose, ContextSummary: summary})
	if err != nil {
		return "", errors.Join(ErrInvalidRequest, err)
	}
	return proof.Digest, nil
}

func activeModelInvocation(state runState) (*ModelInvocation, bool) {
	if len(state.ModelInvocations) == 0 {
		return nil, false
	}
	last := &state.ModelInvocations[len(state.ModelInvocations)-1]
	if last.Status == ModelInvocationPending || last.Status == ModelInvocationCompleted {
		return last, true
	}
	return nil, false
}

type modelEffectReceipt struct {
	Response  model.Response               `json:"response"`
	ErrorCode string                       `json:"errorCode,omitempty"`
	Evidence  *jsoncontract.OpaqueEvidence `json:"evidence"`
}

const modelEffectEvidence = "agent-model-effect-response-v1"

func loadModelEffect(ctx context.Context, runtime *kernel.Runtime, runID string, inv ModelInvocation) (kernel.Effect, error) {
	effect, err := runtime.LoadEffect(ctx, inv.ID)
	if err != nil {
		return effect, errors.Join(ErrModelOutcomeUnknown, err)
	}
	expectedKind := "model"
	if inv.Purpose == ModelInvocationContextSummary {
		expectedKind = "summary"
	}
	if effect.ID != inv.ID || effect.RunID != runID || inv.RunID != runID || effect.Kind != expectedKind {
		return kernel.Effect{}, errors.Join(ErrModelOutcomeUnknown, ErrInvalidModelResponse)
	}
	return effect, nil
}

func (r *Runner) originalModelEffect(ctx context.Context, runID string, inv ModelInvocation) (kernel.Effect, error) {
	if inv.SamplingPlan == nil {
		return kernel.Effect{}, ErrModelOutcomeUnknown
	}
	effect, err := loadModelEffect(ctx, r.runtime, runID, inv)
	if err != nil {
		return effect, err
	}
	input, err := json.Marshal(inv.SamplingPlan.request(inv.Request))
	if err != nil || !bytes.Equal(effect.Input, input) {
		return kernel.Effect{}, errors.Join(ErrModelOutcomeUnknown, ErrInvalidModelResponse)
	}
	return effect, nil
}

// ReadModelResponse reads the public response for a completed or consumed
// invocation in ViewState. Provider replay remains internal to execution.
func ReadModelResponse(ctx context.Context, runtime *kernel.Runtime, inv ModelInvocation) (model.Response, error) {
	effect, err := loadModelEffect(ctx, runtime, inv.RunID, inv)
	if err != nil {
		return model.Response{}, err
	}
	response, err := decodeModelEffect(effect, inv)
	response.ProviderReplay = nil
	return response, err
}

func decodeModelEffect(effect kernel.Effect, inv ModelInvocation) (model.Response, error) {
	var receipt modelEffectReceipt
	if (inv.Status != ModelInvocationCompleted && inv.Status != ModelInvocationConsumed) ||
		(effect.Phase != kernel.EffectRecorded && effect.Phase != kernel.EffectConsumed) ||
		json.Unmarshal(effect.Outcome, &receipt) != nil || receipt.ErrorCode != inv.ErrorCode ||
		jsoncontract.RestoreOpaque(modelEffectEvidence, &receipt.Response, receipt.Evidence) != nil ||
		!validModelInvocationReceipt(inv, receipt.Response) {
		return model.Response{}, errors.Join(ErrModelOutcomeUnknown, ErrInvalidModelResponse)
	}
	return receipt.Response, nil
}

func (r *Runner) originalModelReceipt(ctx context.Context, runID string, inv ModelInvocation) (model.Response, error) {
	effect, err := r.originalModelEffect(ctx, runID, inv)
	if err != nil || effect.Phase != kernel.EffectRecorded {
		return model.Response{}, errors.Join(ErrModelOutcomeUnknown, err)
	}
	return decodeModelEffect(effect, inv)
}

func replaceLastModelInvocation(state *runState, invocation ModelInvocation) bool {
	if state == nil || len(state.ModelInvocations) == 0 ||
		state.ModelInvocations[len(state.ModelInvocations)-1].ID != invocation.ID {
		return false
	}
	state.ModelInvocations[len(state.ModelInvocations)-1] = cloneModelInvocation(invocation)
	return true
}

func consumeLastModelInvocation(state *runState, now time.Time) (ModelInvocation, bool) {
	if state == nil || len(state.ModelInvocations) == 0 {
		return ModelInvocation{}, false
	}
	index := len(state.ModelInvocations) - 1
	invocation := state.ModelInvocations[index]
	if invocation.Status != ModelInvocationCompleted {
		return ModelInvocation{}, false
	}
	consumedAt := now.UTC()
	invocation.Status = ModelInvocationConsumed
	invocation.ConsumedAt = &consumedAt
	consumed := cloneModelInvocation(invocation)
	// The original Effect retains the physical input and outcome.
	invocation.Request = model.Request{}
	invocation.CatalogFingerprints = nil
	invocation.SamplingPlan = nil
	state.ModelInvocations[index] = invocation
	return consumed, true
}

func cloneModelInvocation(value ModelInvocation) ModelInvocation {
	value.ContextSummary = cloneContextSummaryBinding(value.ContextSummary)
	value.SamplingPlan = cloneSamplingPlan(value.SamplingPlan)
	value.Request = model.CloneRequest(value.Request)
	value.CatalogFingerprints = append([]string(nil), value.CatalogFingerprints...)
	if value.RetryAfter != nil {
		retryAfter := value.RetryAfter.UTC()
		value.RetryAfter = &retryAfter
	}
	if value.CompletedAt != nil {
		completed := value.CompletedAt.UTC()
		value.CompletedAt = &completed
	}
	if value.ConsumedAt != nil {
		consumed := value.ConsumedAt.UTC()
		value.ConsumedAt = &consumed
	}
	return value
}

func validModelInvocations(values []ModelInvocation) bool {
	seenPhysical := make(map[[3]string]struct{})
	for index, invocation := range values {
		if !validContextSummaryInvocation(invocation) || !contextSummaryInputBytesWithinPolicy(invocation) ||
			(invocation.SamplingPlan != nil && (invocation.Status == ModelInvocationConsumed ||
				!invocation.SamplingPlan.valid(invocation.Request))) {
			return false
		}
		if strings.TrimSpace(invocation.ID) == "" || strings.TrimSpace(invocation.RunID) == "" ||
			invocation.SourceRevision == 0 || len(invocation.RequestHash) != sha256.Size*2 ||
			invocation.CreatedAt.IsZero() {
			return false
		}

		if invocation.DispatchAttempt > invocation.ExecutionAttempt || (invocation.DispatchAttempt != 0 && invocation.DispatchAttempt != invocation.ExecutionAttempt) {
			return false
		}
		switch invocation.Status {
		case ModelInvocationPending, ModelInvocationCompleted:
			if index != len(values)-1 || strings.TrimSpace(invocation.Request.InvocationID) != invocation.ID ||
				((invocation.Provider != "" || invocation.BindingFingerprint != "") && !validBindingFingerprint(invocation.BindingFingerprint)) ||
				!validCatalogFingerprints(invocation.Request.Tools, invocation.CatalogFingerprints) {
				return false
			}
			hash, err := modelInvocationRequestHash(invocation.Request, invocation.CatalogFingerprints, invocation.Provider, invocation.BindingFingerprint, invocation.Purpose, invocation.ContextSummary)
			if err != nil || hash != invocation.RequestHash {
				return false
			}
			if invocation.Status == ModelInvocationPending {
				awaitRetry := invocation.ExecutionAttempt != 0 && invocation.DispatchAttempt == 0
				if invocation.ErrorCode != "" || invocation.HasOutputItems || awaitRetry != (invocation.RetryAfter != nil) ||
					(invocation.RetryAfter != nil && invocation.RetryAfter.IsZero()) {
					return false
				}
			} else if invocation.RetryAfter != nil || invocation.CompletedAt == nil || !validModelInvocationIdentity(invocation) {
				return false
			}
		case ModelInvocationConsumed:
			if len(invocation.CatalogFingerprints) != 0 || invocation.RetryAfter != nil || invocation.CompletedAt == nil || invocation.ConsumedAt == nil || !validModelInvocationIdentity(invocation) {
				return false
			}
		default:
			return false
		}
		if invocation.Provider != "" && invocation.BindingFingerprint != "" &&
			(invocation.Status == ModelInvocationCompleted || invocation.Status == ModelInvocationConsumed) {
			key := [3]string{invocation.Provider, invocation.BindingFingerprint, invocation.ProviderResponseID}
			if _, duplicate := seenPhysical[key]; duplicate {
				return false
			}
			seenPhysical[key] = struct{}{}
		}
	}
	return true
}

func validCatalogFingerprints(definitions []tools.Definition, fingerprints []string) bool {
	if len(definitions) != len(fingerprints) {
		return false
	}
	for _, fingerprint := range fingerprints {
		if len(fingerprint) != sha256.Size*2 {
			return false
		}
		if _, err := hex.DecodeString(fingerprint); err != nil {
			return false
		}
	}
	return true
}

// Completion normalizes the same committed receipt for live and recovered
// execution. The callers retain their distinct original authority checks.
func completeModelInvocation(inv *ModelInvocation, response model.Response, err error, rejected bool, now time.Time) model.Response {
	if rejected {
		response = model.BillingOnlyResponse(response)
		inv.ErrorCode = model.ClassifiedErrorCode(err)
		if inv.ErrorCode == "" {
			inv.ErrorCode = rejectedModelResponseCode
		}
	}
	inv.Status = ModelInvocationCompleted
	inv.ProviderResponseID = strings.TrimSpace(response.ResponseID)
	inv.HasOutputItems = hasModelOutputItems(response)
	inv.RetryAfter = nil
	if inv.CompletedAt == nil {
		inv.CompletedAt = &now
	}
	return model.CloneResponse(response)
}

func validModelInvocationIdentity(inv ModelInvocation) bool {
	if strings.TrimSpace(inv.ProviderResponseID) != inv.ProviderResponseID {
		return false
	}
	return (inv.Provider == "" && inv.BindingFingerprint == "") ||
		(inv.Provider != "" && validBindingFingerprint(inv.BindingFingerprint) && inv.ProviderResponseID != "")
}

func validModelInvocationReceipt(inv ModelInvocation, response model.Response) bool {
	if !validModelInvocationIdentity(inv) || inv.ProviderResponseID != strings.TrimSpace(response.ResponseID) ||
		(inv.Provider != "" && inv.ProviderResponseID != response.ResponseID) || inv.HasOutputItems != hasModelOutputItems(response) {
		return false
	}
	if inv.ErrorCode != "" {
		return response.Usage != nil && model.ValidUsage(response.Usage)
	}
	return model.ValidResponse(response)
}

func hasModelOutputItems(response model.Response) bool {
	return len(response.Artifacts) != 0 || len(response.HostedToolCalls) != 0
}

func validBindingFingerprint(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && hex.EncodeToString(decoded) == value
}

func declaresProviderIdentity(client model.Client) bool {
	if _, ok := client.(model.RequestProviderNamer); ok {
		return true
	}
	_, ok := client.(model.ProviderNamer)
	return ok
}

func modelBindingFingerprint(client model.Client, request model.Request) string {
	if binder, ok := client.(model.RequestBindingFingerprinter); ok {
		return binder.BindingFingerprintForRequest(request)
	}
	return ""
}

func providerName(client model.Client, request model.Request) string {
	if namer, ok := client.(model.RequestProviderNamer); ok {
		return strings.TrimSpace(namer.ProviderNameForRequest(request))
	}
	if namer, ok := client.(model.ProviderNamer); ok {
		return strings.TrimSpace(namer.ProviderName())
	}
	return ""
}

// matchesFrozenProviderBinding is evaluated before reclaiming a persisted
// pending intent as well as at physical dispatch. A changed Host binding must
// not acquire another durable Model execution attempt simply to be rejected.
func matchesFrozenProviderBinding(client model.Client, invocation ModelInvocation) bool {
	if !matchesProviderBindingForRequest(client, invocation, invocation.Request) {
		return false
	}
	return invocation.SamplingPlan == nil || matchesProviderBindingForRequest(client, invocation, invocation.SamplingPlan.request(invocation.Request))
}

func matchesProviderBindingForRequest(client model.Client, invocation ModelInvocation, request model.Request) bool {
	if invocation.Provider == "" && declaresProviderIdentity(client) {
		return false
	}
	if providerName(client, request) != invocation.Provider {
		return false
	}
	if invocation.Provider == "" && invocation.BindingFingerprint == "" {
		return true // No external Provider identity was declared by this Client.
	}
	return validBindingFingerprint(invocation.BindingFingerprint) &&
		modelBindingFingerprint(client, request) == invocation.BindingFingerprint
}

func (runner *Runner) ensureModelInvocation(
	ctx context.Context, snapshot kernel.Snapshot, state runState,
) (kernel.Snapshot, runState, ModelInvocation, error) {
	if invocation, ok := activeModelInvocation(state); ok {
		if invocation.Status == ModelInvocationPending && !matchesFrozenProviderBinding(runner.model, *invocation) {
			return snapshot, state, ModelInvocation{}, ErrProviderBindingMismatch
		}
		return snapshot, state, cloneModelInvocation(*invocation), nil
	}
	invocation, err := runner.buildInvocation(ctx, snapshot, state)
	if err != nil {
		return snapshot, state, ModelInvocation{}, err
	}
	if !matchesFrozenProviderBinding(runner.model, invocation) {
		return snapshot, state, ModelInvocation{}, ErrInvalidRequest
	}
	state.ModelInvocations = append(state.ModelInvocations, cloneModelInvocation(invocation))
	encoded, err := encodeState(state)
	if err != nil {
		return kernel.Snapshot{}, runState{}, ModelInvocation{}, err
	}
	next, err := runner.commitNativeTransition(ctx, snapshot, kernel.Mutation{
		Status: kernel.RunStatusRunning, State: encoded, Checkpoint: snapshot.Checkpoint,
		Events: []kernel.EventDraft{{Type: "agent.model_invocation.pending", Message: invocation.ID, Wakeup: true}},
	})
	if err != nil {
		return kernel.Snapshot{}, runState{}, ModelInvocation{}, err
	}
	return next, state, invocation, nil
}

func (runner *Runner) buildUnpreparedModelRequest(ctx context.Context, snapshot kernel.Snapshot, state runState) (model.Request, []tools.Definition, error) {
	definitions, hostedTools, err := runner.resolveSelectedTools(ctx, state.ToolKeys, state.Model, snapshot.Run.DeadlineAt)
	if err != nil {
		return model.Request{}, nil, err
	}
	if err = verifyHostedGrantVersions(state.HostedToolGrants, hostedTools); err != nil {
		return model.Request{}, nil, err
	}
	if err = validateDiscoveryCatalog(state.Discovery, definitions); err != nil {
		return model.Request{}, nil, err
	}
	if state.Discovery != nil && state.Discovery.RunID != snapshot.Run.ID {
		return model.Request{}, nil, ErrToolDiscoveryInvalid
	}
	definitions = filterLoadedDiscoveryTools(definitions, state.Discovery)
	definitions, hostedTools, messages := projectModelPreparation(state, definitions, hostedTools)
	request := model.Request{
		RunID: snapshot.Run.ID, Model: state.Model, ModelOptions: cloneRawJSON(state.ModelOptions),
		OutputContract:  model.CloneOutputContract(state.OutputContract),
		MaxOutputTokens: state.MaxModelOutputTokens,
		Messages:        messages, Tools: definitions, HostedTools: model.CloneHostedTools(hostedTools),
		RequireToolCall: state.RequireToolCall && (len(definitions) != 0 || len(hostedTools) != 0),
	}
	if state.CompletionRepair {
		zero := 0
		request.Tools, request.RequireToolCall, request.HostedToolCallLimit = nil, false, &zero
	}
	request, err = runner.normalizeModelPolicy(ctx, request)
	if err != nil {
		return model.Request{}, nil, err
	}
	// Capture Catalog authority before Host-owned, model-facing projection.
	// The final Request and original Catalog fingerprints are both hashed into
	// the same durable ModelInvocation, never recomputed on resume.
	return request, append([]tools.Definition(nil), request.Tools...), nil
}

// The pre-intent message projection is pure. Recovery can verify a committed
// Context candidate against the exact durable state without selecting Tools,
// calling a Provider, resolving a window or measuring tokens.
func projectModelPreparation(state runState, definitions []tools.Definition, hostedTools []model.HostedTool) ([]tools.Definition, []model.HostedTool, []model.Message) {
	messages := model.CloneMessages(state.Messages)
	if len(state.BlockedToolKeys) != 0 {
		definitions = definitionsWithoutKeys(definitions, state.BlockedToolKeys)
		hostedTools = hostedToolsWithoutKeys(hostedTools, state.BlockedToolKeys)
		messages = withBlockedToolGuidance(messages, state.BlockedToolKeys)
	}
	definitions, hostedTools, messages = projectToolProgress(state, definitions, hostedTools, messages)
	if hint := automaticAllowanceHint(state); hint != "" {
		messages = withSystemGuidance(messages, hint)
	}
	return definitions, hostedTools, messages
}

func (runner *Runner) buildInvocation(ctx context.Context, snapshot kernel.Snapshot, state runState) (ModelInvocation, error) {
	request, definitions, err := runner.buildUnpreparedModelRequest(ctx, snapshot, state)
	if err != nil {
		return ModelInvocation{}, err
	}
	preparation := &modelPreparation{run: snapshot.Run, client: runner.model, now: runner.clock.Now(),
		original: model.CloneRequest(request), catalog: definitions, budget: runner.boundedBudget}
	defer preparation.close()
	if summaryEligible(snapshot, state) {
		if runner.contextSummary == nil {
			return ModelInvocation{}, ErrInvalidRequest
		}
		planned, ok, planErr := runner.contextSummary.plan(ctx, runner, snapshot, state, preparation)
		if planErr != nil {
			return ModelInvocation{}, planErr
		}
		if ok {
			return planned, nil
		}
	}
	ctx = context.WithValue(ctx, modelPreparationKey{}, preparation)
	if runner.boundedContext != nil {
		prepared, err := runner.prepareBoundedContext(ctx, snapshot, request)
		if err != nil {
			return ModelInvocation{}, err
		}
		request = prepared
	} else if runner.prepareModelRequest != nil {
		prepared, prepareErr := runner.prepareModelRequest(ctx, model.CloneRequest(request))
		if prepareErr != nil {
			return ModelInvocation{}, prepareErr
		}
		if !validPreparedModelRequest(request, prepared) {
			return ModelInvocation{}, ErrInvalidRequest
		}
		request = model.CloneRequest(prepared)
	}
	return preparation.finish(ctx, request)
}

// PrepareModelRequest may project messages and visible Tool schemas before the
// intent is sealed. It may add immutable Host binding metadata and option defaults,
// but never override caller options, granted Tool keys, provider targets or budgets.
// The physical request uses the sealed fields.
func validPreparedModelRequest(original, prepared model.Request) bool {
	// The preparer may freeze new Host binding metadata, but cannot replace metadata already supplied.
	bindingOriginal := original
	if !additivePreparedOptions(original.ModelOptions, prepared.ModelOptions) {
		return false
	}
	bindingOriginal.ModelOptions = prepared.ModelOptions
	if bindingOriginal.BindingRef == "" {
		bindingOriginal.BindingRef = prepared.BindingRef
	}
	if bindingOriginal.PromptCacheKey == "" {
		bindingOriginal.PromptCacheKey = prepared.PromptCacheKey
	}
	if bindingOriginal.PreviousResponseID == "" {
		bindingOriginal.PreviousResponseID = prepared.PreviousResponseID
	}
	return model.ValidateRequestBinding(prepared) == nil && len(prepared.Messages) > 0 && sameModelRequestIdentity(bindingOriginal, prepared) &&
		prepared.MaxOutputTokens == original.MaxOutputTokens &&
		reflect.DeepEqual(prepared.HostedToolCallLimit, original.HostedToolCallLimit) &&
		prepared.RequireToolCall == original.RequireToolCall &&
		preparedOutputToolsWithinAuthority(original.Tools, prepared.Tools) &&
		reflect.DeepEqual(original.HostedTools, prepared.HostedTools)
}

func sameModelRequestIdentity(frozen, candidate model.Request) bool {
	return frozen.BindingRef == candidate.BindingRef && frozen.PromptCacheKey == candidate.PromptCacheKey && frozen.PreviousResponseID == candidate.PreviousResponseID && frozen.RunID == candidate.RunID && frozen.InvocationID == candidate.InvocationID &&
		frozen.Model == candidate.Model && reflect.DeepEqual(frozen.ModelOptions, candidate.ModelOptions) &&
		reflect.DeepEqual(frozen.OutputContract, candidate.OutputContract)
}

// A model-facing schema may narrow or specialize a registered Tool before the
// intent is frozen. Execution still uses the registered Catalog definition.
func preparedOutputToolsWithinAuthority(registered, projected []tools.Definition) bool {
	return toolSubset(registered, projected, localAuthorityKey, func(original, candidate tools.Definition) bool {
		return candidate.Name == original.Name && candidate.Terminal == original.Terminal && tools.ValidateDefinition(candidate) == nil
	})
}

func catalogFingerprintsForRequest(registered, projected []tools.Definition) ([]string, error) {
	byKey := make(map[string]tools.Definition, len(registered))
	for _, definition := range registered {
		byKey[definition.Key] = definition
	}
	var fingerprints []string
	for _, definition := range projected {
		original, ok := byKey[definition.Key]
		if !ok {
			return nil, ErrToolDiscoveryDenied
		}
		hash, err := definitionFingerprint(original)
		if err != nil {
			return nil, err
		}
		fingerprints = append(fingerprints, hash)
	}
	return fingerprints, nil
}

// A durable invocation permits only budget restrictions and filtering already
// authorized Tool declarations at physical dispatch. All model-visible bytes
// (messages, Tool schemas and descriptions) are sealed before intent commit.
func validDispatchModelRequest(frozen, candidate model.Request) bool {
	return sameModelRequestIdentity(frozen, candidate) &&
		reflect.DeepEqual(frozen.Messages, candidate.Messages) &&
		dispatchLocalToolsWithinIntent(frozen.Tools, candidate.Tools) &&
		dispatchHostedToolsWithinIntent(frozen.HostedTools, candidate.HostedTools) &&
		dispatchToolChoiceWithinIntent(frozen, candidate) &&
		dispatchOutputCeilingWithinIntent(frozen.MaxOutputTokens, candidate.MaxOutputTokens) &&
		dispatchHostedToolCeilingWithinIntent(frozen.HostedToolCallLimit, candidate.HostedToolCallLimit)
}

// A required Tool call may be relaxed only if dispatch restrictions leave no
// callable local or NEW provider-hosted Tools. Budget exhaustion must not turn
// an otherwise enforceable required call into an optional one by accident.
func dispatchToolChoiceWithinIntent(frozen, candidate model.Request) bool {
	if !frozen.RequireToolCall {
		return !candidate.RequireToolCall
	}
	if candidate.RequireToolCall {
		return true
	}
	return len(candidate.Tools) == 0 && (len(candidate.HostedTools) == 0 ||
		(candidate.HostedToolCallLimit != nil && *candidate.HostedToolCallLimit == 0))
}

// A zero output ceiling means unspecified (not zero new tokens). A positive
// bound may be added to an unbounded intent, but never removed or increased.
func dispatchOutputCeilingWithinIntent(frozen, candidate int64) bool {
	return frozen >= 0 && candidate >= 0 && (frozen == 0 || (candidate > 0 && candidate <= frozen))
}

// Active intents retain the Run's exact sampling ceiling across restart.
// Dispatch-only narrowing never rewrites the intent, and consumed receipts
// no longer retain their request.
func modelInvocationsMatchOutputCeiling(invocations []ModelInvocation, ceiling int64) bool {
	for _, invocation := range invocations {
		if (invocation.Status == ModelInvocationPending || invocation.Status == ModelInvocationCompleted) &&
			invocation.Request.MaxOutputTokens != ceiling {
			return false
		}
	}
	return true
}

// A nil native Tool limit is unlimited, while an explicit zero forbids NEW
// calls but still permits previously dispatched completions and provider replay.
func dispatchHostedToolCeilingWithinIntent(frozen, candidate *int) bool {
	if candidate != nil && *candidate < 0 {
		return false
	}
	if frozen == nil {
		return true
	}
	return *frozen >= 0 && candidate != nil && *candidate <= *frozen
}

// Both pre-intent projection and physical dispatch qualify the same
// original keyed Tool subset. Only the allowed per-entry comparison differs.
func toolSubset[T any](original, candidate []T, key func(T) string, matches func(T, T) bool) bool {
	if len(candidate) > len(original) {
		return false
	}
	authorized := make(map[string]T, len(original))
	for _, value := range original {
		k := key(value)
		if _, exists := authorized[k]; k == "" || exists {
			return false
		}
		authorized[k] = value
	}
	for _, value := range candidate {
		k := key(value)
		old, ok := authorized[k]
		if !ok || !matches(old, value) {
			return false
		}
		delete(authorized, k)
	}
	return true
}
func localAuthorityKey(d tools.Definition) string {
	if d.Name == "" {
		return ""
	}
	return d.Key
}
func dispatchLocalToolsWithinIntent(frozen, candidate []tools.Definition) bool {
	return toolSubset(frozen, candidate, localAuthorityKey, func(a, b tools.Definition) bool { return reflect.DeepEqual(a, b) })
}
func dispatchHostedToolsWithinIntent(frozen, candidate []model.HostedTool) bool {
	return toolSubset(frozen, candidate, hostedSamplingKey, func(a, b model.HostedTool) bool { return reflect.DeepEqual(a, b) })
}

// Reusing one physical Provider completion ID for a different durable
// ModelInvocation cannot prove a second generation or authorize a new local
// Tool side effect. Retries of the *same* pending invocation are unaffected.
// Scope this check to the same named Provider binding: independent providers
// and changed Host bindings may legitimately issue colliding opaque IDs.
func duplicatePhysicalProviderResponseID(state runState, current ModelInvocation, responseID string) bool {
	responseID = strings.TrimSpace(responseID)
	if current.Provider == "" || current.BindingFingerprint == "" || responseID == "" {
		return false
	}
	for _, previous := range state.ModelInvocations {
		if previous.ID == current.ID ||
			(previous.Status != ModelInvocationCompleted && previous.Status != ModelInvocationConsumed) {
			continue
		}
		if previous.Provider == current.Provider &&
			previous.BindingFingerprint == current.BindingFingerprint &&
			previous.ProviderResponseID == responseID {
			return true
		}
	}
	return false
}

// The physical Tool subset and its original Catalog fingerprints travel
// together. A narrowed or reordered plan cannot misbind a logical index.
func modelDefinitions(invocation ModelInvocation) ([]tools.Definition, []string) {
	definitions := invocation.Request.Tools
	if p := invocation.SamplingPlan; p != nil {
		definitions = samplingTools(definitions, p.LocalToolKeys, p.OmitLocalTools, localSamplingKey)
	}
	byKey := make(map[string]string, len(invocation.Request.Tools))
	for i, d := range invocation.Request.Tools {
		if i < len(invocation.CatalogFingerprints) {
			byKey[d.Key] = invocation.CatalogFingerprints[i]
		}
	}
	result := make([]tools.Definition, len(definitions))
	fingerprints := make([]string, len(definitions))
	for i, d := range definitions {
		result[i] = tools.CloneDefinition(d)
		fingerprints[i] = byKey[d.Key]
	}
	return result, fingerprints
}
