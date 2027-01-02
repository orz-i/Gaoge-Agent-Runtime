package harness

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	runtimecontext "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/context"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

const (
	parentGoal                      = "parent goal"
	contextFingerprintTestTurn      = "turn-1"
	hostedContextFingerprintToolKey = "provider.image_generation"
)

type contextFingerprintCatalog struct{ definition tools.Definition }

func (catalog contextFingerprintCatalog) Resolve(key string) (tools.Definition, bool) {
	if catalog.definition.Key != key {
		return tools.Definition{}, false
	}
	return tools.CloneDefinition(catalog.definition), true
}

func (catalog contextFingerprintCatalog) List(keys []string) ([]tools.Definition, error) {
	result := make([]tools.Definition, 0, len(keys))
	for _, key := range keys {
		definition, ok := catalog.Resolve(key)
		if !ok {
			return nil, tools.ErrToolNotFound
		}
		result = append(result, definition)
	}
	return result, nil
}

func TestMergeContextRuntimeMessagesDirectGoalDoesNotDuplicateCurrentTurn(t *testing.T) {
	t.Parallel()
	contextMessages := []model.Message{
		{Role: model.RoleSystem, Content: model.TextParts("frozen instructions")},
		{Role: model.RoleUser, Content: model.TextParts(parentGoal)},
	}
	runtimeMessages := []model.Message{
		{Role: model.RoleSystem, Content: model.TextParts("runtime guidance")},
		{Role: model.RoleUser, Content: model.TextParts(parentGoal)},
		{Role: model.RoleAssistant, Content: model.TextParts("live continuation")},
	}

	merged, err := mergeContextRuntimeMessagesForCheckpoint(runtimecontext.Checkpoint{}, contextMessages, runtimeMessages)
	if err != nil {
		t.Fatalf("merge direct goal: %v", err)
	}
	want := []model.Message{
		{Role: model.RoleSystem, Content: model.TextParts("frozen instructions")},
		{Role: model.RoleUser, Content: model.TextParts(parentGoal)},
		{Role: model.RoleSystem, Content: model.TextParts("runtime guidance")},
		{Role: model.RoleAssistant, Content: model.TextParts("live continuation")},
	}
	assertRuntimeMessagesEqual(t, merged, want)
}

func TestContextStaticFingerprintIgnoresSamplingOnlyModelOptions(t *testing.T) {
	t.Parallel()
	seed := &ContextSeed{
		SourcePath: []string{"message-1"},
		Entries: []runtimecontext.Entry{{
			ID: "entry-1", SourceID: "message-1", TurnID: contextFingerprintTestTurn,
			Message: model.Message{Role: model.RoleUser, Content: model.TextParts("keep the immutable prefix stable")},
		}},
	}
	base := ConfigSnapshot{
		Environment: VersionRef{ID: "general", Revision: 7}, AgentSpec: AgentSpec{
			MaxModelOutputTokens: 128, Instructions: "stable system instructions",
			Model: "model-a", ModelOptions: json.RawMessage(`{"temperature":0.2,"reasoning":{"effort":"medium"}}`)},
	}
	first, err := contextStaticFingerprint(base, seed, nil)
	if err != nil {
		t.Fatal(err)
	}
	changedOptions := base
	changedOptions.ModelOptions = json.RawMessage(`{"temperature":0.9,"reasoning":{"effort":"high"},"max_output_tokens":2048}`)
	second, err := contextStaticFingerprint(changedOptions, seed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("sampling-only ModelOptions reset Context fingerprint: %q -> %q", first, second)
	}
	changedModel := base
	changedModel.Model = "model-b"
	third, err := contextStaticFingerprint(changedModel, seed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if third == first {
		t.Fatalf("model identity change did not reset Context fingerprint: %q", third)
	}
}

func TestContextStaticFingerprintIncludesProviderVisibleToolName(t *testing.T) {
	t.Parallel()
	seed := &ContextSeed{
		SourcePath: []string{"message-tool"}, Entries: []runtimecontext.Entry{{
			ID: "entry-tool", SourceID: "message-tool", TurnID: contextFingerprintTestTurn,
			Message: model.Message{Role: model.RoleUser, Content: model.TextParts("use the configured tool")},
		}},
	}
	config := ConfigSnapshot{AgentSpec: AgentSpec{MaxModelOutputTokens: 128, Model: "model-a", ToolKeys: []string{"lookup"}}}
	definition := tools.Definition{
		Key: "lookup", Name: "lookup_v1", Description: "lookup data", InputSchema: json.RawMessage(`{"type":"object"}`),
	}
	first, err := contextStaticFingerprint(config, seed, contextFingerprintCatalog{definition: definition})
	if err != nil {
		t.Fatal(err)
	}
	definition.Name = "lookup_v2"
	second, err := contextStaticFingerprint(config, seed, contextFingerprintCatalog{definition: definition})
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("provider-visible Tool name change did not reset Context fingerprint: %q", first)
	}
}

func TestContextStaticFingerprintUsesFrozenDefinitionVersionForHostedTool(t *testing.T) {
	t.Parallel()
	seed := &ContextSeed{
		SourcePath: []string{"message-hosted"}, Entries: []runtimecontext.Entry{{
			ID: "entry-hosted", SourceID: "message-hosted", TurnID: contextFingerprintTestTurn,
			Message: model.Message{Role: model.RoleUser, Content: model.TextParts("use the hosted image tool")},
		}},
	}
	base := ConfigSnapshot{

		ToolPolicies: []ToolPolicySnapshot{{
			Key: hostedContextFingerprintToolKey, DefinitionVersion: "hosted-definition-v1",
		}}, AgentSpec: AgentSpec{MaxModelOutputTokens: 128, Model: "model-a", ToolKeys: []string{hostedContextFingerprintToolKey}},
	}
	first, err := contextStaticFingerprint(base, seed, contextFingerprintCatalog{})
	if err != nil {
		t.Fatalf("hosted Tool fingerprint required a local Tool registration: %v", err)
	}
	changed := base
	changed.ToolPolicies = []ToolPolicySnapshot{{
		Key: hostedContextFingerprintToolKey, DefinitionVersion: "hosted-definition-v2",
	}}
	second, err := contextStaticFingerprint(changed, seed, contextFingerprintCatalog{})
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("hosted Tool provider-definition change did not reset Context fingerprint: %q", first)
	}
}

func TestContextStaticFingerprintRejectsUnknownToolWithoutFrozenDefinition(t *testing.T) {
	t.Parallel()
	seed := &ContextSeed{
		SourcePath: []string{"message-missing"}, Entries: []runtimecontext.Entry{{
			ID: "entry-missing", SourceID: "message-missing", TurnID: contextFingerprintTestTurn,
			Message: model.Message{Role: model.RoleUser, Content: model.TextParts("use an unknown tool")},
		}},
	}
	_, err := contextStaticFingerprint(
		ConfigSnapshot{AgentSpec: AgentSpec{MaxModelOutputTokens: 128, Model: "model-a", ToolKeys: []string{"missing.tool"}}},
		seed,
		contextFingerprintCatalog{},
	)
	if !errors.Is(err, tools.ErrToolNotFound) {
		t.Fatalf("unknown Tool without a frozen provider definition error=%v", err)
	}
}

func TestMergeContextRuntimeMessagesNestedGoalKeepsParentContextAndChildGoal(t *testing.T) {
	t.Parallel()
	contextMessages := []model.Message{
		{Role: model.RoleSystem, Content: model.TextParts("frozen instructions")},
		{Role: model.RoleUser, Content: model.TextParts("original conversation request")},
	}
	runtimeMessages := []model.Message{
		{Role: model.RoleSystem, Content: model.TextParts("execute this bounded step")},
		{Role: model.RoleUser, Content: model.TextParts("child plan step goal")},
	}

	merged, err := mergeContextRuntimeMessagesForCheckpoint(runtimecontext.Checkpoint{}, contextMessages, runtimeMessages)
	if err != nil {
		t.Fatalf("merge nested goal: %v", err)
	}
	want := []model.Message{
		{Role: model.RoleSystem, Content: model.TextParts("frozen instructions")},
		{Role: model.RoleUser, Content: model.TextParts("original conversation request")},
		{Role: model.RoleSystem, Content: model.TextParts("execute this bounded step")},
		{Role: model.RoleUser, Content: model.TextParts("child plan step goal")},
	}
	assertRuntimeMessagesEqual(t, merged, want)
}

func TestMergeContextRuntimeMessagesStillRejectsRuntimeWithoutUserGoal(t *testing.T) {
	t.Parallel()
	_, err := mergeContextRuntimeMessagesForCheckpoint(runtimecontext.Checkpoint{},
		[]model.Message{{Role: model.RoleUser, Content: model.TextParts(parentGoal)}},
		[]model.Message{{Role: model.RoleSystem, Content: model.TextParts("guidance only")}},
	)
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected invalid request, got %v", err)
	}
}

func TestMergeContextRuntimeMessagesAfterRolloverDoesNotDuplicateToolTranscript(t *testing.T) {
	t.Parallel()
	manager := runtimecontext.NewManager(runtimecontext.Dependencies{})
	call := tools.Call{ID: "call-1", ToolKey: "lookup", Arguments: json.RawMessage(`{"q":"x"}`)}
	first, err := manager.Open(t.Context(), runtimecontext.OpenRequest{
		ScopeID: "session-tool-overlap", StaticFingerprint: runtimecontext.StaticFingerprint("stable"),
		SourcePath: []string{"m1"}, Instructions: "frozen instructions",
		Entries: []runtimecontext.Entry{{
			ID: "entry-m1", SourceID: "m1", TurnID: "turn-1", Message: model.Message{Role: model.RoleUser, Content: model.TextParts(parentGoal)},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	fullToolResult := strings.Repeat(`{"result":"large"}`, 64)
	modelVisible := append(runtimecontext.Materialize(first.Window),
		model.Message{Role: model.RoleAssistant, ToolCalls: []tools.Call{call}},
		model.Message{Role: model.RoleTool, ToolCallID: call.ID, Content: model.TextParts(fullToolResult)},
	)
	compacted, err := manager.CompactToolPressure(first, "run-tool", modelVisible)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := manager.Rollover(t.Context(), runtimecontext.RolloverRequest{
		Previous: first, Window: compacted.Window, Artifacts: compacted.Artifacts, Reason: "tool_pressure",
	})
	if err != nil {
		t.Fatal(err)
	}
	contextMessages := runtimecontext.Materialize(checkpoint.Window)
	runtimeMessages := []model.Message{
		{Role: model.RoleUser, Content: model.TextParts(parentGoal)},
		{Role: model.RoleAssistant, ToolCalls: []tools.Call{call}},
		{Role: model.RoleTool, ToolCallID: call.ID, Content: model.TextParts(fullToolResult)},
		{Role: model.RoleAssistant, Content: model.TextParts("continue after Tool")},
	}

	merged, err := mergeContextRuntimeMessagesForCheckpoint(checkpoint, contextMessages, runtimeMessages)
	if err != nil {
		t.Fatalf("merge rollover Tool transcript: %v", err)
	}
	want := append(model.CloneMessages(contextMessages), model.Message{Role: model.RoleAssistant, Content: model.TextParts("continue after Tool")})
	if len(merged) != len(want) {
		t.Fatalf("rollover merge duplicated transcript: got=%#v want=%#v", merged, want)
	}
	for index := range want {
		if !sameContextModelMessage(merged[index], want[index]) {
			t.Fatalf("message[%d] = %#v want %#v", index, merged[index], want[index])
		}
	}
}

func TestReplaceContextCheckpointUsesExecutionScopedCAS(t *testing.T) {
	t.Parallel()
	manager := runtimecontext.NewManager(runtimecontext.Dependencies{})
	first, err := manager.Open(t.Context(), runtimecontext.OpenRequest{
		ScopeID: "session-cas", StaticFingerprint: runtimecontext.StaticFingerprint("stable"),
		SourcePath: []string{"m1"},
		Entries: []runtimecontext.Entry{{
			ID: "entry-m1", SourceID: "m1", TurnID: "turn-1", Message: model.Message{Role: model.RoleUser, Content: model.TextParts(parentGoal)},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	next, err := manager.Rollover(t.Context(), runtimecontext.RolloverRequest{
		Previous: first, Window: first.Window, Reason: "test_rollover",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := withContextCheckpoint(t.Context(), first)
	if err = ReplaceContextCheckpoint(ctx, "stale-checkpoint", next); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale checkpoint CAS must fail, got %v", err)
	}
	if err = ReplaceContextCheckpoint(ctx, first.ID, next); err != nil {
		t.Fatalf("replace checkpoint: %v", err)
	}
	current, ok := CurrentContextCheckpoint(ctx)
	if !ok || current.ID != next.ID || current.Generation != next.Generation {
		t.Fatalf("active checkpoint was not advanced: %#v ok=%v", current, ok)
	}
}

func TestWithoutContextWindowRemovesCheckpointAndBinding(t *testing.T) {
	t.Parallel()
	manager := runtimecontext.NewManager(runtimecontext.Dependencies{})
	checkpoint, err := manager.Open(t.Context(), runtimecontext.OpenRequest{
		ScopeID: "session-isolated", StaticFingerprint: runtimecontext.StaticFingerprint("stable"),
		SourcePath: []string{"m1"}, Entries: []runtimecontext.Entry{{
			ID: "entry-m1", SourceID: "m1", TurnID: "turn-1",
			Message: model.Message{Role: model.RoleUser, Content: model.TextParts(parentGoal)},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := withContextWindowBinding(withContextCheckpoint(t.Context(), checkpoint), "turn-1", ContextWindowReadOnly)
	isolated := WithoutContextWindow(ctx)
	if _, ok := CurrentContextCheckpoint(isolated); ok {
		t.Fatal("isolated context retained the Harness checkpoint")
	}
	if _, ok := CurrentContextWindowBinding(isolated); ok {
		t.Fatal("isolated context retained the Harness access binding")
	}
	if _, ok := CurrentContextCheckpoint(ctx); !ok {
		t.Fatal("source context checkpoint was mutated")
	}
}

func assertRuntimeMessagesEqual(t *testing.T, got, want []model.Message) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("message count = %d, want %d: %#v", len(got), len(want), got)
	}
	for index := range want {
		if got[index].Role != want[index].Role || !reflect.DeepEqual(got[index].Content, want[index].Content) {
			t.Fatalf("message[%d] = %#v, want %#v", index, got[index], want[index])
		}
	}
}
