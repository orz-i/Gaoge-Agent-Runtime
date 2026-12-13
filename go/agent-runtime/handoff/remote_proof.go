package handoff

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// RemoteShadowState lets the protocol store its MAC in the original wire format.
type RemoteShadowState interface{ SetRemoteProof(string) }

func signShadow(key []byte, domain string, s kernel.Snapshot, state RemoteShadowState, revision uint64, m kernel.Mutation) (json.RawMessage, error) {
	state.SetRemoteProof("")
	mac, err := RemoteProofMAC(key, domain, s, state, revision, m.Status, m.Result, m.Checkpoint, m.ErrorCode, m.ErrorDetail)
	if err != nil {
		return nil, err
	}
	state.SetRemoteProof(hex.EncodeToString(mac))
	return json.Marshal(state)
}

// CreateRemoteShadow records the signed intent. First dispatch still requires admission.
func CreateRemoteShadow(ctx context.Context, rt *kernel.Runtime, key []byte, domain string, state RemoteShadowState, req kernel.CreateRequest) (kernel.Snapshot, error) {
	if rt == nil || state == nil || len(key) < 32 || strings.TrimSpace(domain) == "" {
		return kernel.Snapshot{}, kernel.ErrInvalidInput
	}
	req.Kind = RemoteAgentRunKind
	initial := kernel.Snapshot{Run: kernel.Run{ID: req.ID, Kind: req.Kind, Actor: req.Actor, Thread: req.Thread,
		ParentRunID: req.ParentRunID, LogicalParentRunID: req.LogicalParentRunID, RequestID: strings.TrimSpace(req.RequestID), Goal: req.Goal}}
	encoded, err := signShadow(key, domain, initial, state, 1, kernel.Mutation{Status: kernel.RunStatusRunning})
	if err != nil {
		return kernel.Snapshot{}, err
	}
	req.State = encoded
	return rt.Create(ctx, req)
}

// ApplyRemoteShadow signs the canonical next revision before the original effect CAS.
func ApplyRemoteShadow(ctx context.Context, rt *kernel.Runtime, key []byte, domain string, s kernel.Snapshot, state RemoteShadowState, m kernel.Mutation, start ...json.RawMessage) (kernel.Snapshot, error) {
	if state == nil || len(start) > 1 || len(key) < 32 || strings.TrimSpace(domain) == "" {
		return kernel.Snapshot{}, kernel.ErrInvalidInput
	}
	m.ErrorCode, m.ErrorDetail = strings.TrimSpace(m.ErrorCode), strings.TrimSpace(m.ErrorDetail)
	encoded, err := signShadow(key, domain, s, state, s.Run.Revision+1, m)
	if err != nil {
		return kernel.Snapshot{}, err
	}
	m.State = encoded
	var input json.RawMessage
	if len(start) == 1 {
		input = start[0]
	}
	return CommitRemoteEffect(ctx, rt, s, m, key, domain, input)
}

// RemoteProofMAC signs the complete immutable Kernel execution identity,
// protocol-specific shadow state, revision and projected result. The state
// must exclude its own Proof field. Distinct protocol domains and Host-owned
// keys prevent a Task or Session from impersonating another protocol.
// Signing is not an authorization: only an admitted original physical
// operation may call this helper.
func RemoteProofMAC(
	key []byte, domain string, snapshot kernel.Snapshot, state any,
	revision uint64, status kernel.RunStatus, result *kernel.Result,
	checkpoint *kernel.Checkpoint, errorCode, errorDetail string,
) ([]byte, error) {
	encoded, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return nil, err
	}
	delete(fields, "proof")
	payload := struct {
		Domain             string
		RunID              string
		Kind               kernel.RunKind
		Actor              kernel.ActorRef
		Thread             kernel.ThreadRef
		RequestID          string
		Goal               string
		ParentRunID        string
		LogicalParentRunID string `json:",omitempty"`
		Revision           uint64
		Status             kernel.RunStatus
		State              map[string]json.RawMessage
		Result             *kernel.Result
		Checkpoint         *kernel.Checkpoint
		ErrorCode          string
		ErrorDetail        string
	}{
		Domain: domain, RunID: snapshot.Run.ID, Kind: snapshot.Run.Kind,
		Actor: snapshot.Run.Actor, Thread: snapshot.Run.Thread,
		RequestID: snapshot.Run.RequestID, Goal: snapshot.Run.Goal,
		ParentRunID: snapshot.Run.ParentRunID, LogicalParentRunID: snapshot.Run.LogicalParentRunID,
		Revision: revision, Status: status, State: fields,
		Result: result, Checkpoint: checkpoint, ErrorCode: errorCode,
		ErrorDetail: errorDetail,
	}
	wire, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(wire)
	return mac.Sum(nil), nil
}

// VerifyRemoteProof never accepts mutable Kernel snapshots or equal IDs
// without the original Host key and exact signed state, including terminal
// status, result and return/no-effect facts.
func VerifyRemoteProof(key []byte, domain string, snapshot kernel.Snapshot, state any, proof string) bool {
	if len(key) < 32 || strings.TrimSpace(domain) == "" || len(proof) != sha256.Size*2 {
		return false
	}
	actual, err := hex.DecodeString(proof)
	if err != nil {
		return false
	}
	expected, err := RemoteProofMAC(key, domain, snapshot, state,
		snapshot.Run.Revision, snapshot.Run.Status, snapshot.Result,
		snapshot.Checkpoint, snapshot.Run.ErrorCode, snapshot.Run.ErrorDetail)
	return err == nil && hmac.Equal(actual, expected)
}
