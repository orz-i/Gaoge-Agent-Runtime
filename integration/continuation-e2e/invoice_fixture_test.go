package continuatione2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	postgresmodels "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres/models"
	runtimecontext "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/context"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
	"gorm.io/gorm"
)

const (
	invoiceFixtureLeaseDuration = 5 * time.Second
	invoiceFixtureTurn          = "invoice"
	invoiceFixtureTool          = "invoice.record_subtotal"
	invoiceFixtureSubtotalCall  = "record-invoice-subtotal"
	invoiceFixtureArchiveCall   = "read-archived-shipping"
	invoiceFixturePrompt        = "Record the subtotal for 3 units at 1700 cents, recover archived shipping_cents, and report the invoice total in cents."
	invoiceFixtureAnswer        = "invoice_total_cents=5800"
)

type invoiceFixtureLease struct {
	Status             string
	Revision           uint64
	ExecutionEpoch     uint64
	ExecutionOwner     string
	ExecutionLeaseID   string
	ExecutionExpiresAt *time.Time
	StoreNow           time.Time
}

func readFixtureLease(t *testing.T, ctx context.Context, db *gorm.DB, runID string) invoiceFixtureLease {
	t.Helper()
	var state invoiceFixtureLease
	err := db.WithContext(ctx).Table((postgresmodels.KernelRunRecord{}).TableName()).
		Select("status, revision, execution_epoch, execution_owner, execution_lease_id, execution_expires_at, clock_timestamp() AS store_now").
		Where("run_id = ?", runID).Take(&state).Error
	if err != nil {
		t.Fatal(err)
	}
	return state
}

type invoiceFixtureClock struct{}

func (invoiceFixtureClock) Now() time.Time { return time.Now().UTC() }

func invoiceFixtureToolRegistrations(files string) []tools.Registration {
	return []tools.Registration{
		{
			Definition: tools.Definition{
				Key: invoiceFixtureTool, Name: "record_subtotal", Description: "Calculate and record an invoice subtotal in cents.",
				InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"required":["units","unitPriceCents"],"properties":{"units":{"type":"integer","minimum":1},"unitPriceCents":{"type":"integer","minimum":0}}}`),
			},
			Handler: tools.HandlerFunc(func(_ context.Context, request tools.ExecutionRequest) (tools.ExecutionResult, error) {
				var input struct {
					Units          int `json:"units"`
					UnitPriceCents int `json:"unitPriceCents"`
				}
				if err := json.Unmarshal(request.Call.Arguments, &input); err != nil {
					return tools.ExecutionResult{}, err
				}
				effect := invoiceFixtureEffect{RunID: request.RunID, CallID: request.Call.ID, SubtotalCents: input.Units * input.UnitPriceCents}
				if err := appendFixtureRecord(filepath.Join(files, "ledger.jsonl"), effect); err != nil {
					return tools.ExecutionResult{}, err
				}
				content, err := json.Marshal(effect)
				return tools.ExecutionResult{Content: content, Receipt: tools.Receipt{ExecutionID: request.Call.ID, Disposition: "committed"}}, err
			}),
		},
	}
}

func invoiceFixtureSessionTools(files string) []harness.SessionTool {
	registrations := invoiceFixtureToolRegistrations(files)
	return []harness.SessionTool{{
		Registration: registrations[0],
		Policy: harness.ToolPolicySnapshot{
			DefinitionVersion: "fixture-v1", ApprovalMode: "never", SideEffectLevel: "write",
		},
	}}
}

func invoiceFixtureConfiguredSessionOptions(crash bool) harness.SessionOptions {
	options := invoiceFixtureSessionOptions()
	options.Config = harness.ConfigSnapshot{

		ToolPolicies: []harness.ToolPolicySnapshot{
			{Key: invoiceFixtureTool, DefinitionVersion: "fixture-v1", ApprovalMode: "never", SideEffectLevel: "write"},
			harness.ContextArtifactToolPolicySnapshot(),
		},
		ContextPolicy: runtimecontext.Policy{PreserveRecentTurns: 1, MinimumRecentTurns: 1, MaxCompactionTokens: 128}, AgentSpec: harness.AgentSpec{Model: "fixture-invoice", ToolKeys: []string{invoiceFixtureTool, harness.ContextArtifactToolKey},
			MaxModelOutputTokens: 512},
	}
	if crash {
		options.Transcript = harness.TranscriptSourceFunc(func(_ context.Context, _, _ harness.HostRef, prompt string) (*harness.ContextSeed, error) {
			return &harness.ContextSeed{
				SourcePath: []string{"old-user", "old-answer", "invoice-user"},
				Entries: []runtimecontext.Entry{
					{ID: "old-user", SourceID: "old-user", TurnID: "old", Message: model.Message{Role: model.RoleUser, Content: model.TextParts("Remember the invoice terms.")}},
					{ID: "old-answer", SourceID: "old-answer", TurnID: "old", Message: model.Message{Role: model.RoleAssistant, Content: model.TextParts(strings.Repeat("archived invoice discussion; ", 1000) + "shipping_cents=700")}},
					{ID: "invoice-user", SourceID: "invoice-user", TurnID: invoiceFixtureTurn, Required: true, Message: model.Message{Role: model.RoleUser, Content: model.TextParts(prompt)}},
				},
			}, nil
		})
	}
	return options
}

func invoiceFixtureSessionOptions() harness.SessionOptions {
	return harness.SessionOptions{
		HostThread: harness.HostRef{Kind: "conversation", ID: "invoice-recovery"},
		Actor:      kernel.ActorRef{TenantID: "test-tenant", ActorID: "test-actor"},
		Thread:     kernel.ThreadRef{Kind: "conversation", ID: "invoice-recovery"},
	}
}

func invoiceFixtureRoot(t *testing.T, store harness.Store) (string, harness.Invocation) {
	t.Helper()
	sessionID, err := harness.SessionID(invoiceFixtureSessionOptions().HostThread)
	if err != nil {
		t.Fatal(err)
	}
	turnID, err := harness.TurnID(sessionID, harness.HostRef{Kind: "conversation_turn", ID: invoiceFixtureTurn})
	if err != nil {
		t.Fatal(err)
	}
	invocations, err := store.ListInvocations(t.Context(), turnID)
	if err != nil || len(invocations) != 1 || invocations[0].ParentItemID != "" ||
		invocations[0].ExecutionRefID == "" {
		t.Fatalf("expected one durable direct Agent root: %+v err=%v", invocations, err)
	}
	// The stored root is authoritative. Session.Prompt supplies the host-stable
	// turn ID as RequestID, which need not equal the derived durable Turn ID.
	return turnID, invocations[0]
}

type invoiceFixtureEffect struct {
	RunID         string `json:"runID"`
	CallID        string `json:"callID"`
	SubtotalCents int    `json:"subtotalCents"`
}

type invoiceFixtureModel struct{ logPath string }

func (client invoiceFixtureModel) Generate(_ context.Context, request model.Request) (model.Response, error) {
	if err := appendFixtureRecord(client.logPath, request); err != nil {
		return model.Response{}, err
	}
	var subtotal *invoiceFixtureEffect
	var excerpt string
	for _, message := range request.Messages {
		if message.Role != model.RoleTool {
			continue
		}
		text, textOnly := model.PlainText(message.Content)
		if !textOnly {
			return model.Response{}, errors.New("managed recovery Tool reply was not text-only")
		}
		switch message.ToolCallID {
		case invoiceFixtureSubtotalCall:
			subtotal = &invoiceFixtureEffect{}
			if err := json.Unmarshal([]byte(text), subtotal); err != nil {
				return model.Response{}, err
			}
		case invoiceFixtureArchiveCall:
			var page struct {
				Content string `json:"content"`
				Found   bool   `json:"found"`
			}
			if err := json.Unmarshal([]byte(text), &page); err != nil {
				return model.Response{}, err
			}
			if !page.Found {
				return model.Response{}, errors.New("archived shipping term was not found")
			}
			excerpt = page.Content
		}
	}
	if subtotal == nil {
		return model.Response{ToolCalls: []tools.Call{{ID: invoiceFixtureSubtotalCall, ToolKey: invoiceFixtureTool, Arguments: json.RawMessage(`{"units":3,"unitPriceCents":1700}`)}}}, nil
	}
	if excerpt == "" {
		match := regexp.MustCompile(`artifact_id=([^\s>]+)`).FindStringSubmatch(requestMessages(request))
		if len(match) != 2 {
			return model.Response{}, errors.New("model request has no exact archived context reference")
		}
		arguments, err := json.Marshal(map[string]any{"artifactID": match[1], "query": "shipping_cents=", "limit": 64})
		return model.Response{ToolCalls: []tools.Call{{ID: invoiceFixtureArchiveCall, ToolKey: harness.ContextArtifactToolKey, Arguments: arguments}}}, err
	}
	match := regexp.MustCompile(`shipping_cents=(\d+)`).FindStringSubmatch(excerpt)
	if len(match) != 2 {
		return model.Response{}, errors.New("archive reader omitted the exact invoice shipping amount")
	}
	shipping, err := strconv.Atoi(match[1])
	return model.Response{Content: fmt.Sprintf("invoice_total_cents=%d", subtotal.SubtotalCents+shipping)}, err
}

func invoiceFixtureHasToolResult(messages []model.Message, callID string) bool {
	for _, message := range messages {
		if message.Role == model.RoleTool && message.ToolCallID == callID {
			return true
		}
	}
	return false
}

func requestMessages(request model.Request) string {
	var content strings.Builder
	for _, message := range request.Messages {
		text, textOnly := model.PlainText(message.Content)
		if !textOnly {
			// A diagnostic transcript comparison must never silently drop
			// the frozen media evidence even when this fixture uses text.
			raw, _ := json.Marshal(message.Content)
			content.Write(raw)
		} else {
			content.WriteString(text)
		}
		content.WriteByte('\n')
	}
	return content.String()
}

func appendFixtureRecord(path string, value any) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	encodeErr := json.NewEncoder(file).Encode(value)
	syncErr := file.Sync()
	return errors.Join(encodeErr, syncErr, file.Close())
}

func readFixtureRecords[T any](t *testing.T, path string) []T {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Errorf("close fixture record file: %v", err)
		}
	}()
	decoder := json.NewDecoder(file)
	var records []T
	for {
		var record T
		err := decoder.Decode(&record)
		if errors.Is(err, io.EOF) {
			return records
		}
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
}
