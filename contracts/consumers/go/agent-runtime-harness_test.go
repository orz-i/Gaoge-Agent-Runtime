package consumer

import (
	"context"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	runtimecontext "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/context"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// This deliberately spells out the host persistence port instead of embedding
// harness.Store: adding a required method must trigger compatibility review.
type harnessStoreContract interface {
	CreateSession(context.Context, harness.Session) (harness.Session, bool, error)
	GetSession(context.Context, string) (harness.Session, error)
	CreateTurn(context.Context, harness.Turn) (harness.Turn, bool, error)
	GetTurn(context.Context, string) (harness.Turn, error)
	UpdateTurn(context.Context, harness.Turn, uint64) (harness.Turn, error)
	CreateInvocation(context.Context, harness.Invocation) (harness.Invocation, bool, error)
	GetInvocation(context.Context, string) (harness.Invocation, error)
	GetInvocationByExecutionRefID(context.Context, string) (harness.Invocation, error)
	UpdateInvocation(context.Context, harness.Invocation, uint64) (harness.Invocation, error)
	RetryInvocation(context.Context, string, uint64, string, time.Time) (harness.Invocation, error)
	ListInvocations(context.Context, string) ([]harness.Invocation, error)
	CreateInteraction(context.Context, harness.Interaction, uint64, uint64) (harness.Interaction, bool, error)
	GetInteraction(context.Context, string) (harness.Interaction, error)
	ResolveInteraction(context.Context, harness.Interaction, uint64) (harness.InteractionResolution, error)
	ListInteractions(context.Context, string) ([]harness.Interaction, error)
	PutConfigSnapshot(context.Context, harness.ConfigSnapshot) (harness.ConfigSnapshot, bool, error)
	GetConfigSnapshot(context.Context, string) (harness.ConfigSnapshot, error)
	PutContextCheckpoint(context.Context, runtimecontext.Checkpoint) (runtimecontext.Checkpoint, bool, error)
	GetContextCheckpoint(context.Context, string) (runtimecontext.Checkpoint, error)
	GetActiveContextCheckpoint(context.Context, string) (runtimecontext.Checkpoint, error)
	FindContextCheckpointForPath(context.Context, harness.ContextCheckpointPathQuery) (runtimecontext.Checkpoint, error)
	CommitContextCheckpoint(context.Context, harness.ContextCheckpointCommit) (harness.Turn, error)
	PutContextArtifact(context.Context, runtimecontext.Artifact) (runtimecontext.Artifact, bool, error)
	GetContextArtifact(context.Context, string) (runtimecontext.Artifact, error)
	AppendItem(context.Context, harness.Item) (harness.Item, bool, error)
	GetItem(context.Context, string) (harness.Item, error)
	ListItems(context.Context, string, uint64, int) ([]harness.Item, error)
}

var (
	// The root is the concrete native Runner, not a Host compatibility port.
	_ *agent.Runner = harness.Dependencies{}.Agent

	_                                                                   = harness.AgentSessionOptions{LocalTools: []harness.SessionTool{}, ExploreReads: true, Inputs: (agent.RunInputSource)(nil)}
	_                                                                   = harness.AgentSessionContextOptions{ReadArtifacts: true}
	_                                                                   = runtimecontext.Artifact{Encoding: runtimecontext.ArtifactEncodingLosslessJSON}
	_                                                                   = runtimecontext.Checkpoint{ContentHashEncoding: runtimecontext.CheckpointContentHashEncodingLosslessJSON}
	_ func(harness.AgentSessionOptions) (*harness.SessionClient, error) = harness.OpenAgentSession

	_                                                                                                       = harness.ConfigSnapshot{AgentSpec: harness.AgentSpec{MaxModelOutputTokens: 1024}}
	_ *kernel.Runtime                                                                                       = harness.Dependencies{}.Runtime
	_ func(*kernel.Runtime, context.Context, string, uint64, string) (kernel.Snapshot, error)               = (*kernel.Runtime).Cancel
	_ harness.Store                                                                                         = (harnessStoreContract)(nil)
	_ harnessStoreContract                                                                                  = (harness.Store)(nil)
	_ harness.Store                                                                                         = (*harness.MemoryStore)(nil)
	_ func(harness.Dependencies) (*harness.Runner, error)                                                   = harness.NewRunner
	_ func() *harness.MemoryStore                                                                           = harness.NewMemoryStore
	_ func(*harness.Runner, context.Context, harness.StartRequest) (harness.Snapshot, error)                = (*harness.Runner).StartAgentTurn
	_ func(*harness.Runner, context.Context, string) (harness.Snapshot, error)                              = (*harness.Runner).ResumeTurn
	_ func(*harness.Runner, context.Context, string, string) (harness.Snapshot, error)                      = (*harness.Runner).ReconcileInteraction
	_ func(*harness.SessionClient, context.Context, string) (harness.Snapshot, error)                       = (*harness.SessionClient).Resume
	_ func(*harness.SessionClient, context.Context, string, string, string, string) (agent.RunInput, error) = (*harness.SessionClient).Steer
)

var (
	_                                                                                                                = harness.ContextSeed{WorkingState: &runtimecontext.WorkingState{Version: 1, Goal: "Preserve the Host task state"}}
	_ func(*runtimecontext.WorkingState) *runtimecontext.WorkingState                                                = runtimecontext.CloneWorkingState
	_ func(*runtimecontext.WorkingState) error                                                                       = runtimecontext.ValidateWorkingState
	_ func(*harness.SessionClient, context.Context, string, string, []string) (harness.ContextSourceBoundary, error) = (*harness.SessionClient).ResolveContextSourceBoundaryForPath
)

var (
	_ = harness.ConfigSnapshot{AgentSpec: harness.AgentSpec{MaxModelOutputTokens: 1024}, WorkingStateSummary: &agent.WorkingStateSummaryPolicy{MaxInputTokens: 8192, MaxSerializedBytes: 64 << 10}}
	_ = runtimecontext.WorkingState{Derivation: &runtimecontext.WorkingStateDerivation{Kind: runtimecontext.WorkingStateDerivationSummary}}
)
