package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	runtimebudget "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/budget"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/internal/featurecontrol"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/observability"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/plugin"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runfeed"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

const (
	RunKind kernel.RunKind = "agent"

	autonomousWakeupDelay = time.Second

	// Keep the Agent observer API aligned with the Run Feed vocabulary.
	EventRunStarted          = runfeed.EventRunStarted
	EventRunWaitingInput     = runfeed.EventRunWaitingInput
	EventRunPausedBudget     = runfeed.EventRunPausedBudget
	EventRunPausedUser       = runfeed.EventRunPausedUser
	EventRunPauseRequested   = runfeed.EventRunPauseRequested
	EventRunResumed          = runfeed.EventRunResumed
	EventRunCompleted        = runfeed.EventRunCompleted
	EventRunFailed           = runfeed.EventRunFailed
	EventModelStarted        = runfeed.EventModelStarted
	EventModelDelta          = runfeed.EventModelDelta
	EventModelCompleted      = runfeed.EventModelCompleted
	EventToolRequested       = runfeed.EventToolRequested
	EventToolStarted         = runfeed.EventToolStarted
	EventToolPending         = runfeed.EventToolPending
	EventToolCompleted       = runfeed.EventToolCompleted
	EventInteractionRequired = runfeed.EventInteractionRequired
)

var (
	ErrInvalidRequest       = errors.New("invalid agent run request")
	ErrInvalidModelResponse = errors.New("invalid agent model response")
	ErrModelFailure         = errors.New("agent model failure")
	ErrModelInvocationBusy  = errors.New("agent model invocation is waiting to retry")
	// ErrProviderBindingMismatch means a previously committed named Provider
	// cannot be dispatched by the current Host binding. It is recoverable
	// through restoring the trusted original binding or quarantining the Run,
	// never by rewriting the frozen ModelInvocation or switching targets.
	ErrProviderBindingMismatch = errors.New("agent model provider binding does not match committed invocation")
	ErrToolFailure             = errors.New("agent tool failure")
	// ErrToolOutcomeUnknown indicates an external dispatch intent was
	// committed but its terminal receipt is absent. Do not replay.
	ErrToolOutcomeUnknown = errors.New("agent external tool result is uncertain")
	// The deadline of an externally pending native Tool has elapsed, while
	// its physical result remains unknown. The Run is intentionally blocked
	// for provider-verified or authorized manual reconciliation.
	ErrToolOutcomeOverdue       = errors.New("agent external Tool wait deadline expired with unknown result")
	ErrToolReceiptMismatch      = errors.New("agent tool receipt identity or disposition mismatch")
	ErrToolVerificationRequired = errors.New("agent trusted tool outcome verifier is not configured")
	ErrToolLateResult           = errors.New("agent Tool completed after configured timeout")
	ErrModelLateResult          = errors.New("agent Model completed after configured timeout")
	ErrCallLimit                = errors.New("agent run call limit exceeded")
	ErrBudgetExceeded           = errors.New("agent run budget exceeded")
	ErrUsageUnavailable         = errors.New("agent model usage unavailable for configured token budget")
	ErrApprovalRequired         = errors.New("agent run approval is required")
	ErrRunTerminal              = errors.New("agent run is terminal")
)

// CompletionCorrection describes a recoverable terminal-output contract
// violation. The invalid model response is kept in the durable transcript and
// the same Agent Run is asked to repair only its terminal answer.
type CompletionCorrection struct {
	Code            string
	Message         string
	BlockedToolKeys []string
}

// CompletionPolicy lets a product validate a proposed terminal Agent response
// before the Runtime commits the Run as completed. It cannot mutate topology or
// call the provider; it may only accept the response, request one bounded
// correction, or return a fatal validation error.
type CompletionPolicy interface {
	ValidateCompletion(context.Context, kernel.Run, model.Response) (CompletionCorrection, error)
}

func runInvocation(operation plugin.RunOperation, snapshot kernel.Snapshot) plugin.RunInvocation {
	return plugin.RunInvocation{
		Operation: operation, Kind: snapshot.Run.Kind, RunID: snapshot.Run.ID,
		ParentRunID: snapshot.Run.LogicalParentRunID, Actor: snapshot.Run.Actor, Thread: snapshot.Run.Thread, Goal: snapshot.Run.Goal,
	}
}

// Result is the structured terminal Agent output when hosted Tool facts or artifacts are present.
type Result struct {
	Content         string                 `json:"content,omitempty"`
	HostedToolCalls []model.HostedToolCall `json:"hostedToolCalls,omitempty"`
	Artifacts       []model.ArtifactRef    `json:"artifacts,omitempty"`
	Citations       []string               `json:"citations,omitempty"`
}

// HostedToolCatalog resolves provider-hosted Tool activations by canonical Tool Key.
type HostedToolCatalog interface {
	Resolve(context.Context, string, string) (model.HostedTool, bool, error)
}

// Limits are the common hard ceilings configured for one Agent model/Tool loop.
// The alias keeps Agent composition concise while the vocabulary is shared by
// other feature-owned budget projections.
type Limits = runtimebudget.Limits

// ModelRequestPreparer projects the model-visible request before the durable
// ModelInvocation is committed. This is a request-construction stage, not a
// user-intent classifier or a Host execution-mode router. It must not call a
// provider or expand Tool authority, modify model identity or execution limits.
// The complete request is frozen; recovery never reruns this projection for
// an already-committed pending ModelInvocation.
type ModelRequestPreparer func(context.Context, model.Request) (model.Request, error)

// ChainModelRequestPreparers composes trusted Model request projections in
// order, strictly before the single durable ModelInvocation commit.
func ChainModelRequestPreparers(preparers ...ModelRequestPreparer) ModelRequestPreparer {
	stages := append([]ModelRequestPreparer(nil), preparers...)
	return func(ctx context.Context, request model.Request) (model.Request, error) {
		var err error
		for _, prepare := range stages {
			if prepare == nil {
				return model.Request{}, ErrInvalidRequest
			}
			request, err = prepare(ctx, request)
			if err != nil {
				return model.Request{}, err
			}
		}
		return request, nil
	}
}

// Dependencies explicitly provide the Agent model/Tool loop capabilities.
type Dependencies struct {
	Runtime          *kernel.Runtime
	Model            model.Client
	Clock            kernel.Clock
	Catalog          tools.Catalog
	Executor         tools.Executor
	Approvals        plugin.ApprovalHandler
	ApprovalPolicies []plugin.ApprovalPolicy
	HostedTools      HostedToolCatalog
	ToolDiscovery    ToolDiscovery
	Observers        []plugin.Observer
	Telemetry        []observability.Recorder
	// ToolTimeline projects the fixed Tool lifecycle; it cannot dispatch Tools.
	ToolTimeline *BoundedToolTimelineAdapter
	// PrepareModelRequest is the only pre-commit message/Tool schema projection.
	// After the intent commits, only its frozen physical plan may be dispatched.
	PrepareModelRequest ModelRequestPreparer
	// BoundedContext selects the fixed Context hydration and preparation stage.
	BoundedContext *BoundedContextAdapter
	// BoundedBudget selects the single Run, Model and Tool accounting owner.
	// Its ledger must be the same native Store as Runtime; no split-store executor.
	BoundedBudget *BoundedBudgetAdapter
	// ContextSummary selects the native optional Summary operation.
	ContextSummary *ContextSummaryAdapter
	// NormalizeModelPolicy selects and freezes Host options/route policy before preparation.
	NormalizeModelPolicy ModelPolicyNormalizer
	CompletionPolicies   []CompletionPolicy
	Limits               Limits
	Execution            ExecutionPolicy
	// RunExecution tunes the native computation lease. Nil uses the Runtime defaults.
	RunExecution *RunExecution
	// ToolOutcomeVerifier is a trusted provider-side lookup, used only
	// for reconciling an uncertain native Tool dispatch. It does NOT retry.
	ToolOutcomeVerifier  ToolOutcomeVerifier
	ModelOutcomeVerifier ModelOutcomeVerifier
	// ExternalToolNoEffectVerifier reads receipts for withdrawals before execution.
	ExternalToolNoEffectVerifier ExternalToolNoEffectVerifier
	// DeferResumption leaves resolved approval transitions running for a composed
	// continuation worker. The standalone SDK keeps synchronous behavior by default.
	DeferResumption bool

	// ToolProgressPolicy is copied at composition and frozen in each new Run.
	// It changes read/search strategy only, never grants or physical replay.
	ToolProgressPolicy *ToolProgressPolicy
	// Inputs is an optional trusted read-only Host user-input log.
	Inputs RunInputSource
}

// StartRequest starts one explicitly selected Agent Run.
type StartRequest struct {
	ID                 string
	Actor              kernel.ActorRef
	Thread             kernel.ThreadRef
	RequestID          string
	LogicalParentRunID string
	OriginFingerprint  string
	RetryOf            string `json:",omitempty"`
	Goal               string
	Instructions       string
	Model              string
	ModelOptions       json.RawMessage
	OutputContract     *model.OutputContract
	// MaxModelOutputTokens bounds each model sampling request. Zero leaves the
	// per-request ceiling unspecified; Limits.MaxOutputTokens bounds Run usage.
	MaxModelOutputTokens int64                      `json:"maxModelOutputTokens,omitempty"`
	WorkingStateSummary  *WorkingStateSummaryPolicy `json:"workingStateSummary,omitempty"`
	ToolKeys             []string
	RequiredToolKeys     []string
	// InitialToolKeys are already authorized local tools shown on the first
	// model request when discovery is active. Unlike RequiredToolKeys, they
	// do NOT impose a mandatory invocation before completion.
	InitialToolKeys  []string
	HostedToolGrants []HostedToolGrant
	DeadlineAt       *time.Time
	Limits           Limits
	// CallAllowance is a renewable segment allowance, never the absolute hard ceiling.
	CallAllowance *CallAllowance
}

// Runner owns only the Agent model and Tool loop, not Host intent routing.
type Runner struct {
	runtime                  *kernel.Runtime
	model                    model.Client
	clock                    kernel.Clock
	catalog                  tools.Catalog
	executor                 tools.Executor
	approvals                plugin.ApprovalHandler
	boundedContext           *BoundedContextAdapter
	boundedBudget            *BoundedBudgetAdapter
	runBudget                *runBudgetAdmission
	contextSummary           *ContextSummaryAdapter
	approvalPolicies         *plugin.ApprovalPolicySet
	hostedTools              HostedToolCatalog
	discovery                ToolDiscovery
	observers                *plugin.ObserverSet
	telemetry                *observability.Set
	toolTimeline             *BoundedToolTimelineAdapter
	prepareModelRequest      ModelRequestPreparer
	modelPolicyNormalizer    ModelPolicyNormalizer
	completionPolicies       []CompletionPolicy
	toolProgressPolicy       *ToolProgressPolicy
	inputs                   RunInputSource
	inputBinding             string
	limits                   Limits
	execution                ExecutionPolicy
	runExecution             *RunExecution
	activeRunLease           *kernel.ExecutionLease
	externalRunLease         bool
	defaultRunOwner          bool
	toolOutcomeVerifier      ToolOutcomeVerifier
	externalNoEffectVerifier ExternalToolNoEffectVerifier
	modelOutcomeVerifier     ModelOutcomeVerifier
	modelLimiter             *callLimiter
	toolLimiter              *callLimiter
	deferResume              bool

	hasApprovalPolicies bool
}

// View is an isolated public projection of one persisted Agent Run. It exposes
// the durable transcript and bounded usage state without leaking the private
// execution representation or allowing callers to mutate Kernel state.
type View struct {
	Messages             []model.Message
	Model                string
	ModelOptions         json.RawMessage
	OutputContract       *model.OutputContract
	MaxModelOutputTokens int64                      `json:"maxModelOutputTokens,omitempty"`
	WorkingStateSummary  *WorkingStateSummaryPolicy `json:"workingStateSummary,omitempty"`
	ToolKeys             []string
	RequiredToolKeys     []string
	Budget               runtimebudget.Snapshot
	CallAllowance        *CallAllowance
	AutoAllowance        *AutoAllowanceProgress
	ModelInvocations     []ModelInvocation
	PendingTool          *PendingToolView

	ToolProgressPolicy   *ToolProgressPolicy
	InputBinding         string
	InputCursor          uint64
	PauseRequested       bool
	PauseCode            string
	PauseReason          string
	PendingSteering      []SteeringRecord
	AppliedSteeringCount uint64
}

// ViewState decodes an isolated public view from a Kernel Agent snapshot.
func ViewState(snapshot kernel.Snapshot) (View, error) {
	state, err := decodeState(snapshot.State)
	if err != nil {
		return View{}, err
	}
	var allowance *CallAllowance
	if state.CallAllowance != nil {
		allowance = state.CallAllowance.Clone()
	}
	pauseCode := ""
	pauseReason := state.PausedReason
	if state.PauseRequest != nil {
		pauseCode = state.PauseRequest.Code
		pauseReason = state.PauseRequest.Reason
	} else if snapshot.Run.Status == kernel.RunStatusPausedUser {
		pauseCode = snapshot.Run.ErrorCode
		if pauseReason == "" {
			pauseReason = snapshot.Run.ErrorDetail
		}
	}
	return View{
		Messages:             model.CloneMessagesWithoutProviderReplay(state.Messages),
		Model:                state.Model,
		ModelOptions:         cloneRawJSON(state.ModelOptions),
		OutputContract:       model.CloneOutputContract(state.OutputContract),
		MaxModelOutputTokens: state.MaxModelOutputTokens,
		WorkingStateSummary:  CloneWorkingStateSummaryPolicy(state.WorkingStateSummary),
		ToolKeys:             append([]string(nil), state.ToolKeys...),
		RequiredToolKeys:     append([]string(nil), state.RequiredToolKeys...),
		Budget:               state.Budget,
		CallAllowance:        allowance,
		AutoAllowance:        autoAllowanceProgress(state.CallAllowance),
		ModelInvocations:     publicModelInvocations(state.ModelInvocations),
		PendingTool:          publicPendingTool(snapshot, state.toolWait()),

		ToolProgressPolicy:   cloneToolProgressPolicy(state.ToolProgressPolicy),
		InputBinding:         state.InputBinding,
		InputCursor:          state.InputCursor,
		PauseRequested:       state.PauseRequest != nil,
		PauseCode:            pauseCode,
		PauseReason:          pauseReason,
		PendingSteering:      append([]SteeringRecord(nil), state.PendingSteering...),
		AppliedSteeringCount: state.AppliedSteeringCount,
	}, nil
}

// Strip opaque provider replay only at the public boundary.
func publicModelInvocations(values []ModelInvocation) []ModelInvocation {
	invocations := make([]ModelInvocation, len(values))
	for index, invocation := range values {
		messages := invocation.Request.Messages
		invocation.Request.Messages = nil
		invocations[index] = cloneModelInvocation(invocation)
		invocations[index].Request.Messages = model.CloneMessagesWithoutProviderReplay(messages)
	}
	return invocations
}

type agentClock struct{}

func (agentClock) Now() time.Time { return time.Now() }

// NewRunner constructs the Agent loop; Host selection and task routing remain external.
func NewRunner(dependencies Dependencies) (*Runner, error) {
	if dependencies.Runtime == nil || dependencies.Model == nil ||
		(dependencies.Catalog == nil) != (dependencies.Executor == nil) {
		return nil, ErrInvalidRequest
	}
	if !validBoundedBudgetComposition(dependencies) || !validBoundedContextComposition(dependencies) ||
		dependencies.ContextSummary != nil && !validSummaryComposition(dependencies) {
		return nil, ErrInvalidRequest
	}
	if summary := dependencies.ContextSummary; summary != nil {
		dependencies.BoundedContext = summary.bounded
	}
	progressPolicy, err := normalizeToolProgressPolicy(dependencies.ToolProgressPolicy, dependencies.Catalog)
	if err != nil {
		return nil, err
	}
	var inputBinding string
	if dependencies.Inputs != nil {
		inputBinding = dependencies.Inputs.BindingID()
		if !validInputBinding(inputBinding) {
			return nil, ErrInvalidRequest
		}
	}
	observers, err := plugin.NewObserverSet(dependencies.Observers...)
	if err != nil {
		return nil, errors.Join(ErrInvalidRequest, err)
	}
	telemetry, err := observability.NewSet(dependencies.Telemetry...)
	if err != nil {
		return nil, errors.Join(ErrInvalidRequest, err)
	}
	approvalPolicies, err := plugin.NewApprovalPolicySet(dependencies.ApprovalPolicies...)
	if err != nil {
		return nil, errors.Join(ErrInvalidRequest, err)
	}
	if !validAgentLimits(dependencies.Limits) {
		return nil, ErrInvalidRequest
	}
	if dependencies.Limits.MaxLLMCalls == 0 {
		dependencies.Limits.MaxLLMCalls = 8
	}
	if dependencies.Limits.MaxToolCalls == 0 {
		dependencies.Limits.MaxToolCalls = 16
	}
	if dependencies.Clock == nil {
		dependencies.Clock = agentClock{}
	}
	execution, err := dependencies.Execution.Resolve()
	if err != nil {
		return nil, errors.Join(ErrInvalidRequest, err)
	}
	var runExecution *RunExecution
	if dependencies.RunExecution != nil {
		if !validRunExecution(*dependencies.RunExecution, execution) {
			return nil, ErrInvalidRequest
		}
		copied := *dependencies.RunExecution
		runExecution = &copied
	} else {
		runExecution, err = defaultRunExecution(dependencies.Runtime, execution)
		if err != nil {
			return nil, err
		}
	}
	// Resolve the model policy once for the lifetime of this Runner.
	policyNormalizer := dependencies.NormalizeModelPolicy
	if policyNormalizer == nil {
		if owned, ok := dependencies.Model.(SelectedModelPolicyClient); ok {
			policyNormalizer = owned.NormalizeModelPolicy
		}
	}
	return &Runner{
		runtime: dependencies.Runtime, model: dependencies.Model, clock: dependencies.Clock, catalog: dependencies.Catalog,
		executor: dependencies.Executor, approvals: dependencies.Approvals,
		hostedTools: dependencies.HostedTools, discovery: dependencies.ToolDiscovery, observers: observers, telemetry: telemetry, approvalPolicies: approvalPolicies,
		completionPolicies:       compactCompletionPolicies(dependencies.CompletionPolicies),
		toolProgressPolicy:       progressPolicy,
		inputs:                   dependencies.Inputs,
		inputBinding:             inputBinding,
		limits:                   dependencies.Limits,
		execution:                execution,
		runExecution:             runExecution,
		defaultRunOwner:          dependencies.RunExecution == nil,
		toolOutcomeVerifier:      dependencies.ToolOutcomeVerifier,
		modelOutcomeVerifier:     dependencies.ModelOutcomeVerifier,
		modelLimiter:             newCallLimiter(execution.Model.MaxConcurrency),
		toolLimiter:              newCallLimiter(execution.Tool.MaxConcurrency),
		toolTimeline:             dependencies.ToolTimeline,
		boundedContext:           dependencies.BoundedContext,
		boundedBudget:            dependencies.BoundedBudget,
		contextSummary:           dependencies.ContextSummary,
		prepareModelRequest:      dependencies.PrepareModelRequest,
		hasApprovalPolicies:      len(dependencies.ApprovalPolicies) != 0,
		modelPolicyNormalizer:    policyNormalizer,
		deferResume:              dependencies.DeferResumption,
		externalNoEffectVerifier: dependencies.ExternalToolNoEffectVerifier,
	}, nil
}

// ObservesKernelRuntime identifies the Runtime shared by the Agent's commands.
func (runner *Runner) ObservesKernelRuntime(runtime *kernel.Runtime) bool {
	return runner != nil && runtime != nil && runner.runtime == runtime
}

// StartRun creates and drives one Agent Run until terminal or approval wait.
func (runner *Runner) StartRun(ctx context.Context, request StartRequest) (kernel.Snapshot, error) {
	return runner.startRun(ctx, request, false)
}

// PrepareRun durably creates an explicit Agent Run without dispatching a Model
// or Tool call. This is deferred execution admission, not a user Intent router
// or a distinct Agent mode. The Host must compose a continuation worker for
// the wakeup; delegation may outlive the parent's Tool timeout.
func (runner *Runner) PrepareRun(ctx context.Context, request StartRequest) (kernel.Snapshot, error) {
	return runner.startRun(ctx, request, true)
}

func (runner *Runner) startRun(ctx context.Context, request StartRequest, deferred bool) (kernel.Snapshot, error) {
	if runner == nil || strings.TrimSpace(request.Goal) == "" ||
		((!runner.defaultRunOwner || request.LogicalParentRunID != "" || request.RetryOf != "") && strings.TrimSpace(request.ID) == "") {
		// Native durability cannot recover an uncertain Create when the
		// caller never knew the generated Run ID. RequestID alone is not a
		// Store-enforced unique idempotency key.
		return kernel.Snapshot{}, nativeStartNoEffect(ErrInvalidRequest)
	}
	if strings.TrimSpace(request.ID) == "" {
		id, idErr := runner.runtime.NewID("run")
		if idErr != nil {
			return kernel.Snapshot{}, nativeStartNoEffect(idErr)
		}
		request.ID = id
	}
	encoded, err := runner.prepareStartState(ctx, request)
	if err != nil {
		return kernel.Snapshot{}, nativeStartNoEffect(err)
	}
	created, createErr := runner.createPreparedRun(ctx, request, encoded)
	if createErr != nil {
		if kernel.IsRunBudgetEnrollmentDenied(createErr) {
			return kernel.Snapshot{}, nativeStartNoEffect(createErr)
		}
		return kernel.Snapshot{}, createErr
	}
	out, err := runner.withNativeSegment(ctx, created, func(ctx context.Context, scoped *Runner, current kernel.Snapshot) (kernel.Snapshot, error) {
		return scoped.invokeNativeRun(ctx, current, runInvocation(plugin.RunStart, current), func(ctx context.Context) (kernel.Snapshot, error) {
			return scoped.continuePreparedRun(ctx, current, deferred)
		})
	})
	if IsNativeStartNoEffect(err) {
		err = errors.Unwrap(err)
	}
	return out, err
}

// prepareStartState freezes the original request before Run creation.
func (runner *Runner) prepareStartState(ctx context.Context, request StartRequest) (json.RawMessage, error) {
	parented := request.LogicalParentRunID != ""
	if ValidateWorkingStateSummaryPolicy(request.WorkingStateSummary) != nil ||
		(request.WorkingStateSummary != nil && (runner.contextSummary == nil || parented || request.MaxModelOutputTokens <= 0)) {
		return nil, ErrInvalidRequest
	}
	if request.WorkingStateSummary != nil {
		if err := runner.validateOutputCapability(ctx, request.Model, workingStateSummaryContract()); err != nil {
			return nil, err
		}
	}
	if request.MaxModelOutputTokens < 0 || parented != (request.OriginFingerprint != "") ||
		(parented && (request.RetryOf != "" || !validFrozenOriginFingerprint(request.OriginFingerprint))) {
		return nil, ErrInvalidRequest
	}
	if err := runner.validateOutputCapability(ctx, request.Model, request.OutputContract); err != nil {
		return nil, err
	}
	local, hosted, err := runner.resolveSelectedTools(ctx, request.ToolKeys, request.Model, request.DeadlineAt)
	if err != nil {
		return nil, err
	}
	for _, definition := range local {
		if definition.Key == ToolDiscoveryKey || definition.Name == discoveryToolName {
			return nil, ErrToolDiscoveryInvalid
		}
	}
	for _, native := range hosted {
		if native.Key == ToolDiscoveryKey {
			// The reserved SDK control must never be shadowed by a provider
			// Hosted Tool, including an Eager Run with fewer than 16 locals.
			return nil, ErrToolDiscoveryInvalid
		}
	}
	grants, err := normalizedHostedToolGrants(request.HostedToolGrants)
	if err != nil {
		return nil, err
	}
	toolKeys := normalizedToolKeys(request.ToolKeys)
	if !validHostedGrantSnapshot(grants, toolKeys) {
		return nil, ErrInvalidRequest
	}
	if err = verifyHostedGrantVersions(grants, hosted); err != nil {
		return nil, err
	}
	// Initial tools must be actual authorized local definitions, not opaque
	// Hosted grants or names supplied by the model/search adapter. Enforce
	// this for both Eager and Discovery sized runs.
	localKeys := make([]string, 0, len(local))
	for _, definition := range local {
		localKeys = append(localKeys, definition.Key)
	}
	if !toolKeysContainAll(normalizedToolKeys(localKeys), normalizedToolKeys(request.InitialToolKeys)) {
		return nil, ErrInvalidRequest
	}
	discovery, err := runner.freezeToolDiscovery(request, local)
	if err != nil {
		return nil, err
	}
	limits, err := resolveRunLimits(runner.limits, request.Limits)
	if err != nil {
		return nil, err
	}
	allowance, err := resolvedCallAllowance(request.CallAllowance, limits)
	if err != nil {
		return nil, err
	}

	requiredToolKeys := normalizedToolKeys(request.RequiredToolKeys)
	if !toolKeysContainAll(toolKeys, requiredToolKeys) {
		return nil, ErrInvalidRequest
	}
	state := runState{
		OriginFingerprint:    request.OriginFingerprint,
		Messages:             []model.Message{{Role: model.RoleUser, Content: model.TextParts(strings.TrimSpace(request.Goal))}},
		Model:                strings.TrimSpace(request.Model),
		ModelOptions:         cloneRawJSON(request.ModelOptions),
		OutputContract:       model.CloneOutputContract(request.OutputContract),
		MaxModelOutputTokens: request.MaxModelOutputTokens,
		WorkingStateSummary:  CloneWorkingStateSummaryPolicy(request.WorkingStateSummary),
		ToolKeys:             toolKeys,
		RequiredToolKeys:     requiredToolKeys,
		HostedToolGrants:     grants,
		Discovery:            discovery,
		Budget:               runtimebudget.Snapshot{Limits: limits},
		CallAllowance:        allowance,

		ToolProgressPolicy: freezeToolProgressPolicy(runner.toolProgressPolicy, toolKeys),
	}
	if !parented {
		state.InputBinding = runner.inputBinding
	}
	if instructions := strings.TrimSpace(request.Instructions); instructions != "" {
		state.Messages = append([]model.Message{{Role: model.RoleSystem, Content: model.TextParts(instructions)}}, state.Messages...)
	}
	return encodeState(state)
}

func (runner *Runner) createPreparedRun(ctx context.Context, request StartRequest, encoded json.RawMessage) (kernel.Snapshot, error) {
	var enrollment *runtimebudget.RunEnrollment
	if a := runner.boundedBudget; a != nil {
		var e error
		enrollment, e = a.creationBudget(ctx, strings.TrimSpace(request.ID))
		if e != nil {
			return kernel.Snapshot{}, nativeStartNoEffect(e)
		}
		if enrollment != nil && enrollment.Binding.ParentRunID != request.LogicalParentRunID {
			return kernel.Snapshot{}, nativeStartNoEffect(runtimebudget.ErrLedgerConflict)
		}
	}
	return runner.runtime.Create(ctx, kernel.CreateRequest{
		ID: request.ID, Kind: RunKind, Actor: request.Actor, Thread: request.Thread,
		Budget:            enrollment,
		ExecutionRequired: true,
		RetryOf:           request.RetryOf,
		RequestID:         request.RequestID, LogicalParentRunID: request.LogicalParentRunID,
		Goal: request.Goal, DeadlineAt: request.DeadlineAt, State: encoded,
		Events: []kernel.EventDraft{{
			Type: "agent.started", Message: "Agent loop started", Wakeup: true,
			WakeupAt: agentWakeupAt(runner.clock.Now()),
		}},
	})
}

func (runner *Runner) continuePreparedRun(ctx context.Context, snapshot kernel.Snapshot, deferred bool) (kernel.Snapshot, error) {
	if deferred {
		return snapshot, nil
	}
	// Physical admission already bound the only execution owner.
	runner.publishRunEvent(ctx, snapshot, EventRunStarted, false)
	driven, driveErr := runner.drive(ctx, snapshot)
	if driveErr != nil && driven.Run.ID == "" {
		return snapshot, driveErr
	}
	return driven, driveErr
}

// ResolveApproval resumes one waiting Agent Run with an explicit decision.
func (runner *Runner) ResolveApproval(
	ctx context.Context, runID string, expectedRevision uint64, response plugin.ApprovalResponse,
) (kernel.Snapshot, error) {
	if runner == nil || runner.approvals == nil {
		return kernel.Snapshot{}, ErrApprovalRequired
	}
	snapshot, state, err := runner.loadState(ctx, runID)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	if snapshot.Run.Revision != expectedRevision {
		return kernel.Snapshot{}, kernel.ErrConflict
	}
	if state.WorkingStateSummary != nil && !runner.SupportsContextSummary() {
		return snapshot, ErrInvalidRequest
	}
	if snapshot.Run.Status != kernel.RunStatusWaitingInput || len(state.PendingCalls) == 0 {
		return kernel.Snapshot{}, ErrApprovalRequired
	}
	return runner.resolveApproval(ctx, snapshot, state, response)
}

func (runner *Runner) resolveApproval(
	ctx context.Context, snapshot kernel.Snapshot, state runState, response plugin.ApprovalResponse,
) (kernel.Snapshot, error) {
	binding, ok := approvalForPendingCall(snapshot, state)
	if !ok || snapshot.Checkpoint.Status != kernel.CheckpointPending {
		return kernel.Snapshot{}, ErrApprovalRequired
	}
	state.PendingApproval = binding
	resolved, err := runner.approvals.ResolveToolApproval(snapshot.Checkpoint, response)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	if !validResolvedApproval(snapshot.Checkpoint, resolved, response.Decision) {
		return kernel.Snapshot{}, ErrApprovalRequired
	}
	var applied plugin.ApprovalResponse
	if json.Unmarshal(resolved.Response, &applied) != nil || applied.Decision != response.Decision || applied.Comment != strings.TrimSpace(response.Comment) {
		return snapshot, ErrApprovalRequired
	}
	event := kernel.EventDraft{Type: "interaction.resolved", Message: "Tool call approved", Wakeup: true}
	if response.Decision == plugin.ApprovalReject {
		// Rejection resolves and consumes the exact original call without
		// charging a physical Tool invocation.
		call, ok := nextPendingCall(state)
		if !ok {
			return runner.fail(ctx, snapshot, state, "agent.state_invalid", ErrInvalidRequest)
		}
		state.consumeToolCall(call, rejectedToolContent(response.Comment), false)
		event.Type, event.Message = "tool.rejected", "Tool call rejected"
	}
	encoded, err := encodeState(state)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	proof := featurecontrol.Seal(snapshot.Run.ID, snapshot.Run.Revision,
		string(kernel.ControlApproval), snapshot.Checkpoint.ID, encoded, resolved)
	running, _, err := runner.runtime.ApplyControl(ctx, snapshot.Run.ID, snapshot.Run.Revision,
		kernel.ControlGuard{Kind: kernel.ControlApproval, CheckpointID: snapshot.Checkpoint.ID}, kernel.Mutation{
			Status: kernel.RunStatusRunning, State: encoded, Checkpoint: resolved,
			Events: []kernel.EventDraft{event},
		}, proof)
	if err != nil {
		return snapshot, err
	}
	if _, bound := runner.runtime.BoundExecutionLease(); runner.deferResume || bound {
		return running, nil
	}
	return runner.Resume(ctx, running.Run.ID, running.Run.Revision)
}

// LoadRun returns one Agent Run snapshot for parent orchestrators and recovery.
func (runner *Runner) LoadRun(ctx context.Context, runID string) (kernel.Snapshot, error) {
	if runner == nil || runner.runtime == nil {
		return kernel.Snapshot{}, ErrInvalidRequest
	}
	return runner.runtime.Load(ctx, runID)
}

// Resume continues one running Agent after a persisted approval resolution.
func (runner *Runner) Resume(ctx context.Context, runID string, expectedRevision uint64) (kernel.Snapshot, error) {
	snapshot, state, err := runner.loadState(ctx, runID)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	if state.WorkingStateSummary != nil && !runner.SupportsContextSummary() {
		return snapshot, ErrInvalidRequest
	}
	if snapshot.Run.Revision != expectedRevision {
		return kernel.Snapshot{}, kernel.ErrConflict
	}
	if snapshot.Run.Status == kernel.RunStatusWaitingInput {
		return snapshot, ErrApprovalRequired
	}
	if snapshot.Run.Status != kernel.RunStatusRunning {
		return snapshot, ErrRunTerminal
	}
	if externalInputPending(snapshot) {
		return snapshot, kernel.ErrEffectPending
	}
	if state.ToolAdmission != nil && state.ToolAdmission.Phase == toolAdmissionEvaluating {
		return snapshot, ErrApprovalRequired
	}
	if state.ExternalToolCancellation != nil {
		return snapshot, nil
	}
	if invocation, active := activeModelInvocation(state); active && invocation.Status == ModelInvocationPending && invocation.DispatchAttempt != 0 {
		repaired, recoveryErr := runner.ReconcileModelOutcome(ctx, runID, expectedRevision)
		if recoveryErr != nil {
			if repaired.Run.ID != "" {
				return repaired, errors.Join(ErrModelOutcomeUnknown, recoveryErr)
			}
			return snapshot, errors.Join(ErrModelOutcomeUnknown, recoveryErr)
		}
		snapshot = repaired
		state, err = decodeState(snapshot.State)
		if err != nil {
			return snapshot, err
		}
	}
	if invocation, active := activeModelInvocation(state); active && invocation.RetryAfter != nil &&
		runner.clock.Now().UTC().Before(invocation.RetryAfter.UTC()) {
		// A Queue WakeupAt is not an execution grant. Every Agent or
		// Store-fenced Resume obeys the same persisted Feature due time.
		return snapshot, ErrModelInvocationBusy
	}
	if state.ToolDispatchID != "" {
		repaired, recoveryErr := runner.reconcileToolReceipt(ctx, snapshot, state, state.ToolDispatchID)
		if recoveryErr != nil {
			return repaired, errors.Join(runner.unresolvedToolReturn(state), recoveryErr)
		}
		return repaired, nil
	}
	// Lease the computation segment before admitting any new Model or Tool call.
	resumed, resumeErr := runner.withNativeSegment(ctx, snapshot, func(physicalCtx context.Context, physical *Runner, admitted kernel.Snapshot) (kernel.Snapshot, error) {
		invocation := runInvocation(plugin.RunResume, admitted)
		return physical.invokeNativeRun(physicalCtx, admitted, invocation, func(nextCtx context.Context) (kernel.Snapshot, error) {
			return physical.drive(nextCtx, admitted)
		})
	})
	if resumeErr != nil && resumed.Run.ID == "" {
		return snapshot, resumeErr
	}
	return resumed, resumeErr
}
