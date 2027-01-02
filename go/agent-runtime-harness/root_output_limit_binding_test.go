package harness_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	runtimecontext "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/context"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/jsoncontract"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
)

// Substitute the persisted aggregate at the actual native Create boundary.
// The Runner itself remains concrete, with its original Runtime and callbacks.
type rootPolicyCreateCutStore struct {
	*memory.Store
	policy    map[string]any
	pending   bool
	intentCut resumeTurnFaultStore
}

func (s *rootPolicyCreateCutStore) Create(ctx context.Context, record kernel.Record, events []kernel.EventDraft) (kernel.Snapshot, error) {
	// Preserve the typed encoder's field ordering and reseal the alternative
	// aggregate. The fixture exercises a valid but different frozen policy,
	// not a corrupt opaque-state digest.
	decoder := json.NewDecoder(bytes.NewReader(record.State))
	if _, err := decoder.Token(); err != nil {
		return kernel.Snapshot{}, err
	}
	var canonical bytes.Buffer
	canonical.WriteByte('{')
	first := true
	var seal jsoncontract.OpaqueEvidence
	written := map[string]bool{}
	appendField := func(key string, raw json.RawMessage) {
		if !first {
			canonical.WriteByte(',')
		}
		first = false
		k, _ := json.Marshal(key)
		canonical.Write(k)
		canonical.WriteByte(':')
		canonical.Write(raw)
	}
	for decoder.More() {
		tok, err := decoder.Token()
		if err != nil {
			return kernel.Snapshot{}, err
		}
		key := tok.(string)
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return kernel.Snapshot{}, err
		}
		if key == "_originalStateEvidence" {
			if err := json.Unmarshal(raw, &seal); err != nil {
				return kernel.Snapshot{}, err
			}
			continue
		}
		// Insert a newly present policy field before the Tool declarations.
		if key == "toolKeys" {
			for _, field := range []string{"maxModelOutputTokens", "workingStateSummary"} {
				if v, ok := s.policy[field]; ok && !written[field] {
					encoded, err := json.Marshal(v)
					if err != nil {
						return kernel.Snapshot{}, err
					}
					if string(encoded) != "null" && string(encoded) != "0" {
						appendField(field, encoded)
					}
					written[field] = true
				}
			}
		}
		if v, ok := s.policy[key]; ok {
			raw, err = json.Marshal(v)
			if err != nil {
				return kernel.Snapshot{}, err
			}
			written[key] = true
			if string(raw) == "null" || string(raw) == "0" {
				continue
			}
		}
		appendField(key, raw)
	}
	canonical.WriteByte('}')
	seal, err := jsoncontract.SealOpaqueFields(seal.Version, canonical.Bytes(), seal.Fields)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	encoded, err := json.Marshal(seal)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	record.State = append(append(append([]byte(nil), canonical.Bytes()[:canonical.Len()-1]...), []byte(`,"_originalStateEvidence":`)...), encoded...)
	record.State = append(record.State, '}')
	saved, err := s.Store.Create(ctx, record, events)
	if err == nil && !s.pending {
		// A committed Create with an interrupted return leaves a real prepared
		// native record for projection/recovery, without any Model call.
		return kernel.Snapshot{}, harness.ErrConflict
	}
	return saved, err
}

func (s *rootPolicyCreateCutStore) Commit(ctx context.Context, id string, revision uint64, mutation kernel.StoreMutation, authority kernel.CommitAuthority) (kernel.Snapshot, bool, error) {
	if s.pending {
		return s.intentCut.Commit(ctx, id, revision, mutation, authority)
	}
	return s.Store.Commit(ctx, id, revision, mutation, authority)
}

type rootOutputBindingFixture struct {
	runs       *memory.Store
	store      *harness.MemoryStore
	original   harness.SessionOptions
	invocation harness.Invocation
	firstError error
	model      *agentSessionModel
}

func newRootOutputBindingFixture(t *testing.T, frozen, actual int64, pending bool) rootOutputBindingFixture {
	t.Helper()
	runs, store := memory.NewStore(), harness.NewMemoryStore()
	runStore := &rootPolicyCreateCutStore{Store: runs, policy: map[string]any{"maxModelOutputTokens": actual}, pending: pending, intentCut: resumeTurnFaultStore{Store: runs}}
	rt, err := kernel.New(kernel.Dependencies{Store: runStore})
	if err != nil {
		t.Fatal(err)
	}
	client := &agentSessionModel{}
	loop, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: client, PrepareModelRequest: harness.MaterializeContextWindowRequest})
	if err != nil {
		t.Fatal(err)
	}
	host, err := harness.NewRunner(harness.Dependencies{Runtime: rt, Agent: loop,
		Store: store, Context: runtimecontext.NewManager(runtimecontext.Dependencies{})})
	if err != nil {
		t.Fatal(err)
	}
	options := resumeTurnSessionOptions()
	options.Config.MaxModelOutputTokens = frozen
	session, err := host.OpenSession(options)
	if err != nil {
		t.Fatal(err)
	}
	_, firstErr := session.Prompt(t.Context(), "original", "original task")
	sessionID, err := harness.SessionID(options.HostThread)
	if err != nil {
		t.Fatal(err)
	}
	turnID, err := harness.TurnID(sessionID, harness.HostRef{Kind: "conversation_turn", ID: "original"})
	if err != nil {
		t.Fatal(err)
	}
	invocationID, err := harness.AgentInvocationID(turnID, "", "original")
	if err != nil {
		t.Fatal(err)
	}
	invocation, err := store.GetInvocation(t.Context(), invocationID)
	if err != nil {
		t.Fatal(err)
	}
	return rootOutputBindingFixture{runs: runs, store: store, original: options, invocation: invocation, firstError: firstErr, model: client}
}

func TestRootModelOutputCeilingRejectsDifferentStartProjection(t *testing.T) {
	f := newRootOutputBindingFixture(t, 128, 512, false)
	if !errors.Is(f.firstError, harness.ErrConflict) || len(f.model.requests) != 0 {
		t.Fatalf("Config cap 128 accepted native Run cap 512: err=%v generations=%d", f.firstError, len(f.model.requests))
	}
	turn, err := f.store.GetTurn(t.Context(), f.invocation.TurnID)
	if err != nil || turn.Status != harness.TurnAccepted {
		t.Fatalf("mismatched Start projected execution: %+v err=%v", turn, err)
	}
}

func TestRootModelOutputCeilingRejectsDifferentRunBeforeResume(t *testing.T) {
	for _, pending := range []bool{false, true} {
		name := "prepared"
		if pending {
			name = "pending-intent"
		}
		t.Run(name, func(t *testing.T) {
			f := newRootOutputBindingFixture(t, 128, 512, pending)
			client := &agentSessionModel{}
			options := agentSessionOptions(t, f.runs, f.store, client)
			options.Session.HostThread, options.Session.Actor, options.Session.Thread = f.original.HostThread, f.original.Actor, f.original.Thread
			options.Session.Transcript = nil
			options.Session.Config.MaxModelOutputTokens = 512 // Current handle cannot replace original cap 128.
			options.Context.ResolveWindow = func(context.Context, model.Request) (runtimecontext.ModelWindow, error) {
				return runtimecontext.ModelWindow{ContextTokens: 16384, ReservedOutputTokens: 512}, nil
			}
			before, err := options.Runtime.Load(t.Context(), f.invocation.ExecutionRefID)
			if err != nil {
				t.Fatal(err)
			}
			session, err := harness.OpenAgentSession(options)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = session.Resume(t.Context(), "original"); !errors.Is(err, harness.ErrConflict) || len(client.requests) != 0 {
				t.Fatalf("mismatched frozen Config/Run resumed: err=%v generations=%d", err, len(client.requests))
			}
			after, err := options.Runtime.Load(t.Context(), f.invocation.ExecutionRefID)
			if err != nil || after.Run.Revision != before.Run.Revision {
				t.Fatalf("rejected cap mismatch changed Run revision: before=%d after=%d err=%v", before.Run.Revision, after.Run.Revision, err)
			}
		})
	}
}

type protectiveCancelReadFaultStore struct {
	harness.Store
	failMode string
}

func (s *protectiveCancelReadFaultStore) GetConfigSnapshot(ctx context.Context, id string) (harness.ConfigSnapshot, error) {
	if s.failMode == "config" {
		return harness.ConfigSnapshot{}, harness.ErrNotFound
	}
	return s.Store.GetConfigSnapshot(ctx, id)
}
func (s *protectiveCancelReadFaultStore) GetSession(ctx context.Context, id string) (harness.Session, error) {
	if s.failMode == "session" {
		return harness.Session{}, harness.ErrNotFound
	}
	return s.Store.GetSession(ctx, id)
}

func TestRootModelOutputCeilingMismatchStillAllowsProtectiveCancel(t *testing.T) {
	for _, tc := range []struct {
		name       string
		actual     int64
		failConfig bool
	}{
		{"readable-config", 512, false},
		{"unavailable-config", 512, true},
		{"missing-native-ceiling", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRootOutputBindingFixture(t, 128, tc.actual, false)
			client := &agentSessionModel{}
			rt, err := kernel.New(kernel.Dependencies{Store: f.runs})
			if err != nil {
				t.Fatal(err)
			}
			loop, err := agent.NewRunner(agent.Dependencies{Runtime: rt, Model: client})
			if err != nil {
				t.Fatal(err)
			}
			store := &protectiveCancelReadFaultStore{Store: f.store}
			if tc.failConfig {
				store.failMode = "config"
			}
			host, err := harness.NewRunner(harness.Dependencies{Runtime: rt, Agent: loop, Store: store})
			if err != nil {
				t.Fatal(err)
			}
			cancelled, cancelErr := host.Cancel(t.Context(), f.invocation.TurnID, "owner stop")
			actual, err := rt.Load(t.Context(), f.invocation.ExecutionRefID)
			if err != nil || actual.Run.Status != kernel.RunStatusCancelled || len(client.requests) != 0 {
				t.Fatalf("output policy prevented protective stop: status=%s err=%v cancel=%v generations=%d", actual.Run.Status, err, cancelErr, len(client.requests))
			}
			if !tc.failConfig {
				if cancelErr != nil || cancelled.Turn.Status != harness.TurnCancelled {
					t.Fatalf("stopped Run could not settle cancellation: status=%s err=%v", cancelled.Turn.Status, cancelErr)
				}
				if refreshed, err := host.Refresh(t.Context(), f.invocation.TurnID); err != nil || refreshed.Turn.Status != harness.TurnCancelled {
					t.Fatalf("terminal cancellation was not readable: status=%s err=%v", refreshed.Turn.Status, err)
				}
			}
		})
	}
}

func TestRootModelOutputCeilingRequiredWithoutSummary(t *testing.T) {
	options := resumeTurnSessionOptions()
	options.Config.MaxModelOutputTokens = 0
	options.Config.WorkingStateSummary = nil
	if _, err := harness.SealConfigSnapshot("turn", options.Config, time.Now()); !errors.Is(err, harness.ErrInvalidRequest) {
		t.Fatalf("missing root output ceiling accepted: %v", err)
	}
}
