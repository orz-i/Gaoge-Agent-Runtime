package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

const runInputBatchLimit = 16
const runInputTextLimit = 16 << 10
const runInputBatchBytes = 64 << 10

// ErrInputQueueFull describes Host queue capacity, not an exhausted Run budget.
var ErrInputQueueFull = errors.New("agent Host input queue is full")

// RunInput is authenticated Host user input, never a system instruction, Tool
// result, approval, model selection or permission grant. Sequence is assigned
// by the source; IDs and text must remain immutable within the original Run.
type RunInput struct {
	Sequence uint64
	ID       string
	Text     string
}

// RunInputSource is a trusted, read-only Host input log. ReadRunInputs must
// honor ctx, return contiguous records after the cursor, respect both the count
// and 64 KiB total-text bounds, and never dispatch external effects. The Host owns
// authentication, retention and durable storage. BindingID is immutable and
// nonsecret; it is an identity label, not a credential.
type RunInputSource interface {
	BindingID() string
	ReadRunInputs(context.Context, kernel.Run, uint64, int) ([]RunInput, error)
}

func validInputBinding(value string) bool {
	return value != "" && len(value) <= 128 && value == strings.TrimSpace(value) &&
		jsoncontract.ValidateCanonicalUTF8(value) == nil && !strings.ContainsAny(value, "\r\n\x00")
}

func validSteering(id, text string) bool {
	return (id == "" || validInputBinding(id)) && len(text) <= runInputTextLimit &&
		strings.TrimSpace(text) != "" && jsoncontract.ValidateCanonicalUTF8(text) == nil
}

func validRunInput(input RunInput) bool { return input.ID != "" && validSteering(input.ID, input.Text) }

func (s runState) steeringBoundary() bool {
	_, active := activeModelInvocation(s)
	return !active && len(s.PendingCalls) == 0 && s.ToolDispatchID == "" && s.deferredToolCount() == 0 &&
		s.PendingApproval == nil && s.ExternalToolCancellation == nil
}

// Only resume notes may arrive mid-batch. Keep them in the original wire
// format until the first clean boundary, ahead of any newly admitted input.
func (s *runState) steeringMutation(snapshot kernel.Snapshot, notes []SteeringRecord, event kernel.EventDraft) (kernel.Mutation, error) {
	if event.Type != "agent.user_resumed" && !s.steeringBoundary() {
		return kernel.Mutation{}, ErrInvalidRequest
	}
	if s.steeringBoundary() && (len(notes) > 0 || event.Type == "agent.steering_flushed") {
		for _, batch := range [][]SteeringRecord{s.PendingSteering, notes} {
			for _, note := range batch {
				s.Messages = append(s.Messages, model.Message{Role: model.RoleUser, Content: model.TextParts(note.Text)})
			}
		}
		s.PendingSteering = nil
	} else if len(notes) > 0 {
		if len(s.PendingSteering)+len(notes) > runInputBatchLimit {
			return kernel.Mutation{}, ErrInvalidResumeRequest
		}
		s.PendingSteering = append(s.PendingSteering, notes...)
	}
	encoded, err := encodeState(*s)
	event.Wakeup = true
	return kernel.Mutation{Status: kernel.RunStatusRunning, State: encoded, Checkpoint: snapshot.Checkpoint, Events: []kernel.EventDraft{event}}, err
}

func (r *Runner) commitSteering(ctx context.Context, snapshot kernel.Snapshot, state runState, notes []SteeringRecord, event kernel.EventDraft) (kernel.Snapshot, error) {
	event.WakeupAt = agentWakeupAt(r.clock.Now())
	m, err := state.steeringMutation(snapshot, notes, event)
	if err != nil {
		return snapshot, err
	}
	return r.commitNativeTransition(ctx, snapshot, m)
}

func (runner *Runner) admitRunInputs(ctx context.Context, snapshot kernel.Snapshot, state runState, previous *model.Response) (kernel.Snapshot, bool, error) {
	if state.InputBinding == "" {
		return snapshot, false, nil // old Runs never silently enable inputs
	}
	if snapshot.Run.ID == "" || snapshot.Run.Status != kernel.RunStatusRunning {
		return snapshot, false, ErrInvalidRequest
	}
	// The reducer may have consumed a final receipt in its local state, but
	// cannot read inputs over a pending model intent or outstanding Tool work.
	// Its original receipt and the input cursor will commit in the same CAS.
	if !state.steeringBoundary() || runner.inputs == nil || runner.inputBinding != state.InputBinding {
		return snapshot, false, ErrInvalidRequest
	}
	if err := runner.requireNativeAdmission(ctx, snapshot.Run); err != nil {
		return snapshot, false, err
	}
	if runner.inputs.BindingID() != state.InputBinding {
		return snapshot, false, ErrInvalidRequest
	}
	inputs, err := runner.inputs.ReadRunInputs(ctx, snapshot.Run, state.InputCursor, runInputBatchLimit)
	if err != nil {
		return snapshot, false, err
	}
	// Even an empty read is not authorization to finish a cancelled or
	// expired Run. The later mutation still uses the original revision CAS.
	if err = runner.requireNativeAdmission(ctx, snapshot.Run); err != nil {
		return snapshot, false, err
	}
	if len(inputs) == 0 {
		return snapshot, false, nil
	}
	if len(inputs) > runInputBatchLimit {
		return snapshot, false, ErrInvalidRequest
	}
	cursor, size := state.InputCursor, 0
	seen := make(map[string]bool, len(inputs))
	notes := make([]SteeringRecord, len(inputs))
	for i, input := range inputs {
		if cursor == ^uint64(0) || input.Sequence != cursor+1 || !validRunInput(input) || seen[input.ID] {
			return snapshot, false, ErrInvalidRequest
		}
		seen[input.ID] = true
		cursor = input.Sequence
		size += len(input.Text)
		if size > runInputBatchBytes {
			return snapshot, false, ErrInvalidRequest
		}
		notes[i] = SteeringRecord{ID: input.ID, Text: input.Text, Source: "run_input"}
	}
	if previous != nil {
		state.Messages = append(state.Messages, model.Message{Role: model.RoleAssistant,
			Content: model.TextParts(previous.Content), ProviderReplay: model.CloneProviderReplay(previous.ProviderReplay)})
	}

	state.InputCursor = cursor
	data, err := json.Marshal(appliedInputsEventData{Inputs: inputs})
	if err != nil {
		return snapshot, false, err
	}
	next, err := runner.commitSteering(ctx, snapshot, state, notes, kernel.EventDraft{Type: "agent.input_applied", Message: "Host user input applied at a model boundary", Data: data})
	return next, true, err
}

// MemoryRunInputs is a bounded process-local example input log. It does not
// survive process exit. Use a Host durable RunInputSource for durable queued
// delivery. Queued is not applied: late input may require a new Host Turn.
type MemoryRunInputs struct {
	mu      sync.Mutex
	binding string
	logs    map[string][]RunInput
	bytes   int
}

func NewMemoryRunInputs(binding string) (*MemoryRunInputs, error) {
	if !validInputBinding(binding) {
		return nil, ErrInvalidRequest
	}
	return &MemoryRunInputs{binding: binding, logs: make(map[string][]RunInput)}, nil
}

func (queue *MemoryRunInputs) BindingID() string { return queue.binding }

func runInputScope(run kernel.Run) (string, error) {
	if run.Kind != RunKind || run.ID == "" || run.Actor.TenantID == "" || run.Actor.ActorID == "" || run.Thread.Kind == "" || run.Thread.ID == "" {
		return "", ErrInvalidRequest
	}
	value := struct {
		ID     string
		Actor  kernel.ActorRef
		Thread kernel.ThreadRef
	}{run.ID, run.Actor, run.Thread}
	if jsoncontract.ValidateCanonicalUTF8(value) != nil {
		return "", ErrInvalidRequest
	}
	encoded, err := json.Marshal(value)
	return string(encoded), err
}

// Submit appends an idempotent queued input after the Host authenticates and
// loads the original Run. The receipt does not claim atomicity with Run
// completion. Inspect View.InputCursor to determine whether it was applied.
func (queue *MemoryRunInputs) Submit(ctx context.Context, run kernel.Run, id, text string) (RunInput, error) {
	if err := ctx.Err(); err != nil {
		return RunInput{}, err
	}
	input := RunInput{ID: id, Text: text}
	scope, err := runInputScope(run)
	if err != nil || !validRunInput(input) || run.Status != kernel.RunStatusRunning {
		return RunInput{}, ErrInvalidRequest
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	for _, old := range queue.logs[scope] {
		if old.ID == id {
			if old.Text != text {
				return RunInput{}, kernel.ErrConflict
			}
			return old, nil
		}
	}
	if queue.bytes+len(text) > 1<<20 || len(queue.logs[scope]) >= 256 || len(queue.logs) >= 256 && len(queue.logs[scope]) == 0 {
		return RunInput{}, ErrInputQueueFull
	}
	input.Sequence = uint64(len(queue.logs[scope])) + 1
	queue.logs[scope] = append(queue.logs[scope], input)
	queue.bytes += len(text)
	return input, nil
}

// ReleaseRun frees a terminal Run's retained inputs and queue capacity. The
// Host calls it after draining submitters and finishing recovery or handoff of
// unapplied inputs. Releasing the same scope again is safe.
func (queue *MemoryRunInputs) ReleaseRun(ctx context.Context, run kernel.Run) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if run.Status != kernel.RunStatusCompleted && run.Status != kernel.RunStatusFailed && run.Status != kernel.RunStatusCancelled {
		return ErrInvalidRequest
	}
	scope, err := runInputScope(run)
	if err != nil {
		return err
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	for _, input := range queue.logs[scope] {
		queue.bytes -= len(input.Text)
	}
	delete(queue.logs, scope)
	return nil
}

func (queue *MemoryRunInputs) ReadRunInputs(ctx context.Context, run kernel.Run, after uint64, limit int) ([]RunInput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scope, err := runInputScope(run)
	if err != nil || limit < 1 || limit > runInputBatchLimit {
		return nil, ErrInvalidRequest
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	log := queue.logs[scope]
	if after > uint64(len(log)) {
		return nil, ErrInvalidRequest // lost history is not an empty successful read
	}
	var result []RunInput
	bytes := 0
	for _, input := range log[after:] {
		if len(result) == limit || bytes+len(input.Text) > runInputBatchBytes {
			break
		}
		result = append(result, input)
		bytes += len(input.Text)
	}
	return result, nil
}
