package consumer

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/continuation"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

// Keep the full Kernel Store contract explicit so SDK additions cannot hide
// new mandatory transaction methods from external implementations.
type storeContract interface {
	Create(context.Context, kernel.Record, []kernel.EventDraft) (kernel.Snapshot, error)
	DecideBeforeCreate(context.Context, kernel.RunCreationDecision) (kernel.RunCreationDecision, error)
	LoadCreationDecision(context.Context, string) (kernel.RunCreationDecision, error)
	Load(context.Context, string) (kernel.Snapshot, error)
	Commit(context.Context, string, uint64, kernel.StoreMutation, kernel.CommitAuthority) (kernel.Snapshot, bool, error)
	AcquireExecution(context.Context, kernel.ExecutionAcquireRequest) (kernel.ExecutionLease, error)
	RenewExecution(context.Context, kernel.ExecutionRenewRequest) (kernel.ExecutionLease, error)
	ReleaseExecution(context.Context, kernel.ExecutionLease) error
	CheckExecution(context.Context, string, *kernel.ExecutionLease) error
	LoadOwnedRetirement(context.Context, string) (kernel.OwnedRetirementReceipt, error)
	LookupOwnedRetirementForRun(context.Context, string) (kernel.OwnedRetirementReceipt, error)
	LookupChildExecution(context.Context, string) (kernel.ChildExecutionGrant, error)
	FinishChildExecution(context.Context, kernel.ChildExecutionGrant, kernel.ChildExecutionSettlement) error
	RecordPhysicalCallbackReturn(context.Context, kernel.ChildExecutionGrant, uint64, kernel.PhysicalCallbackOutcome, kernel.PhysicalCallbackReturn) error
	LookupPhysicalCallbackReturn(context.Context, kernel.ChildExecutionGrant) (kernel.PhysicalCallbackCompletion, error)
	BeginPhysicalExecution(context.Context, kernel.PhysicalAdmission) (kernel.PhysicalAdmissionResult, error)
	CheckOwnedPhysicalEntry(context.Context, kernel.ChildExecutionGrant, kernel.ExecutionLease, kernel.Snapshot) (kernel.OwnedPhysicalEntryWindow, error)
	VerifyExecutionCustody(context.Context, kernel.Snapshot, kernel.ExecutionCustody) error
	QuarantineExecution(context.Context, kernel.ExecutionQuarantine) error
	RepairExecutionQuarantine(context.Context, kernel.ExecutionQuarantine) error
	ManagedRecoveryAuthority(context.Context) (kernel.ManagedAuthority, error)
	LoadManagedRecovery(context.Context, string) (kernel.ManagedTransfer, error)
	LoadManagedRecoveryByID(context.Context, string) (kernel.ManagedTransfer, error)
	ListEvents(context.Context, string, int64, int) ([]kernel.Event, error)
	ClaimTransitions(context.Context, kernel.TransitionClaimRequest) ([]kernel.TransitionClaim, error)
	AckTransition(context.Context, kernel.TransitionLeaseRequest) error
	RetryTransition(context.Context, kernel.TransitionRetryRequest) error
}

type modelContract interface {
	Generate(context.Context, model.Request) (model.Response, error)
}

type catalogContract interface {
	Resolve(string) (tools.Definition, bool)
	List([]string) ([]tools.Definition, error)
}

type executorContract interface {
	Execute(context.Context, tools.ExecutionRequest) (tools.ExecutionResult, error)
}

type workerContract interface {
	Start(context.Context) error
	Close(context.Context) error
}

type runInputSourceContract interface {
	BindingID() string
	ReadRunInputs(context.Context, kernel.Run, uint64, int) ([]agent.RunInput, error)
}

type memoryRunInputsContract interface {
	agent.RunInputSource
	Submit(context.Context, kernel.Run, string, string) (agent.RunInput, error)
	ReleaseRun(context.Context, kernel.Run) error
}

var (
	_ agent.RunInputSource                                = (runInputSourceContract)(nil)
	_ runInputSourceContract                              = (agent.RunInputSource)(nil)
	_ memoryRunInputsContract                             = (*agent.MemoryRunInputs)(nil)
	_ func(string) (*agent.MemoryRunInputs, error)        = agent.NewMemoryRunInputs
	_ func([]model.Message) []model.Message               = model.CloneMessagesWithoutProviderReplay
	_ kernel.Store                                        = (storeContract)(nil)
	_ storeContract                                       = (kernel.Store)(nil)
	_ model.Client                                        = (modelContract)(nil)
	_ modelContract                                       = (model.Client)(nil)
	_ tools.Catalog                                       = (catalogContract)(nil)
	_ catalogContract                                     = (tools.Catalog)(nil)
	_ tools.Executor                                      = (executorContract)(nil)
	_ executorContract                                    = (tools.Executor)(nil)
	_ workerContract                                      = (*continuation.Worker)(nil)
	_ kernel.Store                                        = (*memory.Store)(nil)
	_ func(kernel.Dependencies) (*kernel.Runtime, error)  = kernel.New
	_ func(agent.Dependencies) (*agent.Runner, error)     = agent.NewRunner
	_ func([]tools.Registration) (*tools.Registry, error) = tools.NewRegistry
	_ continuation.ToolWaitResumer                        = (*agent.Runner)(nil)
)

var (
	_                                                                                                     = agent.StartRequest{WorkingStateSummary: &agent.WorkingStateSummaryPolicy{MaxInputTokens: 8192, MaxSerializedBytes: 64 << 10}}
	_ func(*agent.WorkingStateSummaryPolicy) error                                                        = agent.ValidateWorkingStateSummaryPolicy
	_ func(*agent.WorkingStateSummaryPolicy) *agent.WorkingStateSummaryPolicy                             = agent.CloneWorkingStateSummaryPolicy
	_ func(*agent.BoundedContextAdapter, agent.ContextSummaryPorts) (*agent.ContextSummaryAdapter, error) = agent.NewContextSummaryAdapter
	_                                                                                                     = agent.ModelInvocationContextSummary

	_ func(*agent.Runner) bool = (*agent.Runner).SupportsManagedRecovery
)

var (
	_                                                                                    = (*kernel.Runtime).AdmitPhysicalExecution
	_ func(*kernel.Runtime, context.Context, string) (kernel.ChildExecutionGrant, error) = (*kernel.Runtime).LookupChildExecution
	_ func(*agent.Runner, context.Context, string) error                                 = (*agent.Runner).ReconcilePhysicalExecution
	_ func(*kernel.Runtime) *kernel.Runtime                                              = (*kernel.Runtime).WithoutPhysicalGrant
	_ func([]byte) string                                                                = agent.FrozenOriginFingerprint
	_ func(kernel.Snapshot, []byte) bool                                                 = agent.MatchesFrozenOrigin
	_                                                                                    = agent.Dependencies{
		ApprovalControlPreflight: func(context.Context, kernel.Snapshot) error { return nil },
		StartControlPreflight:    func(context.Context, agent.StartRequest) error { return nil },
	}
)

// SubAgent uses the same original Agent loop, not a composite executor.
var (
	_ handoff.ChildRunner                                           = (*agent.Runner)(nil)
	_ func(handoff.Config) (*handoff.Coordinator, error)            = handoff.New
	_ func(*agent.Runner, kernel.Snapshot, agent.StartRequest) bool = (*agent.Runner).VerifyFrozenStartRequest
	_ func(kernel.Snapshot) bool                                    = agent.TerminalPhysicalEffectsSettled
	_ func(*agent.Runner, *kernel.Runtime, kernel.Snapshot) bool    = (*agent.Runner).QuiescentApprovalCancellation
)

type externalWaitContract interface {
	QueryPendingTool(context.Context, string, string) (*agent.PendingTool, error)
	NotifyExternalToolResultReady(context.Context, agent.ExternalToolResultSignal) (kernel.Snapshot, error)
}

var _ externalWaitContract = (*agent.Runner)(nil)

type hostModel struct {
	t     *testing.T
	calls int
}

func (host *hostModel) Generate(_ context.Context, request model.Request) (model.Response, error) {
	host.calls++
	if request.RunID != "consumer-run" || request.InvocationID == "" || len(request.Messages) == 0 || request.MaxOutputTokens != 1024 {
		host.t.Fatalf("host did not receive durable model identity: %#v", request)
	}
	return model.Response{Content: "hello from the host"}, nil
}

func TestHostRunsAgentWithoutGaoge(t *testing.T) {
	ctx := context.Background()
	runtime, err := kernel.New(kernel.Dependencies{Store: memory.NewStore()})
	if err != nil {
		t.Fatal(err)
	}
	host := &hostModel{t: t}
	runner, err := agent.NewRunner(agent.Dependencies{Runtime: runtime, Model: host})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := runner.StartRun(ctx, agent.StartRequest{
		ID: "consumer-run", Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "actor"},
		Thread: kernel.ThreadRef{Kind: "conversation", ID: "thread"}, Goal: "Say hello",
		MaxModelOutputTokens: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Run.Status != kernel.RunStatusCompleted || snapshot.Result == nil ||
		!json.Valid(snapshot.Result.Content) || host.calls != 1 {
		t.Fatalf("unexpected consumer result: %#v, model calls %d", snapshot, host.calls)
	}
	loaded, err := runtime.Load(ctx, snapshot.Run.ID)
	if err != nil || loaded.Run.Revision != snapshot.Run.Revision || loaded.EventHead == 0 {
		t.Fatalf("load durable result: %#v, %v", loaded, err)
	}
}
