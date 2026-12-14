package agent

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/tools"
)

type completedToolCall struct {
	call   tools.Call
	result string
}

// unproductiveToolKeys enforces a bounded exit from repeated empty Tool
// discovery and recoverable Tool failures. It counts only the latest
// consecutive settled outcomes; an intervening successful/different Tool
// clears the streak. Distinct call IDs and argument changes cannot reset it.
// This is a request-projection guard, rebuilt from durable transcript after
// restart, never an added Tool grant or a retry of an uncertain write.
func unproductiveToolKeys(messages []model.Message) []string {
	keysByCallID := toolCallKeysByID(messages)
	lastKey, count := "", 0
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		if message.Role == model.RoleAssistant && len(message.ToolCalls) == 0 && strings.TrimSpace(model.TextValue(message.Content)) != "" {
			break
		}
		if message.Role != model.RoleTool {
			continue
		}
		key := keysByCallID[message.ToolCallID]
		if key == "" || key != lastKey && lastKey != "" {
			break
		}
		if key == ToolDiscoveryKey {
			var result struct {
				ToolKeys []string `json:"toolKeys"`
			}
			if json.Unmarshal([]byte(model.TextValue(message.Content)), &result) != nil || len(result.ToolKeys) != 0 || !strings.Contains(model.TextValue(message.Content), `"toolKeys"`) {
				break
			}
		} else if !recoverableToolResult(model.TextValue(message.Content)) && !unavailableEvidenceToolResult(model.TextValue(message.Content)) {
			break
		}
		lastKey, count = key, count+1
		if count >= 3 || count >= 2 && (key == ToolDiscoveryKey || unavailableEvidenceToolResult(model.TextValue(message.Content))) {
			return []string{key}
		}
	}
	return nil
}

func repeatedUnchangedToolKeys(messages []model.Message) []string {
	batches := completedToolBatches(messages)
	keys := make([]string, 0)
	seen := make(map[string]struct{})
	for batchIndex, batch := range batches {
		for _, current := range batch {
			if _, exists := seen[current.call.ToolKey]; exists || recoverableToolResult(current.result) {
				continue
			}
			if completedBatchesContain(batches[batchIndex+1:], current) {
				seen[current.call.ToolKey] = struct{}{}
				keys = append(keys, current.call.ToolKey)
			}
		}
	}
	return keys
}

// Explicit denial of fresh source access is final for that member. Two such
// denials of the same delegation Tool (even with different role arguments)
// are sufficient to remove it from future model declarations for this Run.
// No other failed Tool body is interpreted as a capability prohibition.
func unavailableEvidenceToolResult(content string) bool {
	var result struct {
		OK        *bool `json:"ok"`
		Retryable bool  `json:"retryable"`
		Error     struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	return json.Unmarshal([]byte(content), &result) == nil && result.OK != nil && !*result.OK &&
		!result.Retryable && result.Error.Code == "delegation.current_evidence_unavailable"
}

func completedToolBatches(messages []model.Message) [][]completedToolCall {
	batches := make([][]completedToolCall, 0)
	for end := len(messages); end > 0; {
		batch, previousEnd, ok := completedToolBatchEndingAt(messages, end)
		if !ok {
			break
		}
		batches = append(batches, batch)
		end = previousEnd
	}
	return batches
}

func completedBatchesContain(batches [][]completedToolCall, target completedToolCall) bool {
	for _, batch := range batches {
		if completedBatchContains(batch, target) {
			return true
		}
	}
	return false
}

func completedToolBatchEndingAt(messages []model.Message, end int) ([]completedToolCall, int, bool) {
	toolStart := end
	for toolStart > 0 && messages[toolStart-1].Role == model.RoleTool {
		toolStart--
	}
	if toolStart == end || toolStart == 0 {
		return nil, 0, false
	}
	assistantIndex := toolStart - 1
	completed, ok := completedToolCalls(messages[assistantIndex], messages[toolStart:end])
	return completed, assistantIndex, ok
}

func completedToolCalls(assistant model.Message, toolResults []model.Message) ([]completedToolCall, bool) {
	if assistant.Role != model.RoleAssistant || len(assistant.ToolCalls) != len(toolResults) {
		return nil, false
	}
	results := make(map[string]string, len(toolResults))
	for _, toolResult := range toolResults {
		results[toolResult.ToolCallID] = strings.TrimSpace(model.TextValue(toolResult.Content))
	}
	completed := make([]completedToolCall, 0, len(assistant.ToolCalls))
	for _, call := range assistant.ToolCalls {
		result, ok := results[call.ID]
		if !ok || strings.TrimSpace(call.ToolKey) == "" {
			return nil, false
		}
		completed = append(completed, completedToolCall{call: call, result: result})
	}
	return completed, true
}

func completedBatchContains(batch []completedToolCall, target completedToolCall) bool {
	for _, candidate := range batch {
		if candidate.result == target.result && sameToolCall(candidate.call, target.call) {
			return true
		}
	}
	return false
}

func sameToolCall(left tools.Call, right tools.Call) bool {
	return left.ToolKey == right.ToolKey &&
		strings.TrimSpace(string(left.Arguments)) == strings.TrimSpace(string(right.Arguments))
}

func recoverableToolResult(content string) bool {
	var payload struct {
		OK        *bool `json:"ok"`
		Retryable bool  `json:"retryable"`
	}
	if !json.Valid([]byte(content)) || json.Unmarshal([]byte(content), &payload) != nil {
		return false
	}
	return payload.OK != nil && !*payload.OK && payload.Retryable
}

func definitionsWithoutKeys(definitions []tools.Definition, keys []string) []tools.Definition {
	blocked := toolKeySet(keys)
	result := make([]tools.Definition, 0, len(definitions))
	for _, definition := range definitions {
		if _, suppressed := blocked[definition.Key]; !suppressed {
			result = append(result, definition)
		}
	}
	return result
}

func hostedToolsWithoutKeys(hostedTools []model.HostedTool, keys []string) []model.HostedTool {
	blocked := toolKeySet(keys)
	result := make([]model.HostedTool, 0, len(hostedTools))
	for _, hostedTool := range hostedTools {
		if _, suppressed := blocked[hostedTool.Key]; !suppressed {
			result = append(result, hostedTool)
		}
	}
	return result
}

func toolKeySet(keys []string) map[string]struct{} {
	result := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		result[key] = struct{}{}
	}
	return result
}

func toolKeysContainAll(toolKeys, required []string) bool {
	available := toolKeySet(toolKeys)
	for _, key := range required {
		if _, ok := available[key]; !ok {
			return false
		}
	}
	return true
}

func missingRequiredToolKeys(state runState) []string {
	if len(state.RequiredToolKeys) == 0 {
		return nil
	}
	completed := completedToolKeys(state.Messages)
	missing := make([]string, 0, len(state.RequiredToolKeys))
	for _, key := range state.RequiredToolKeys {
		if _, ok := completed[key]; !ok {
			missing = append(missing, key)
		}
	}
	return missing
}

func completedToolKeys(messages []model.Message) map[string]struct{} {
	calls := toolCallKeysByID(messages)
	completed := make(map[string]struct{})
	for _, message := range messages {
		if message.Role != model.RoleTool || toolResultRejectedOrRetryable(model.TextValue(message.Content)) {
			continue
		}
		if key := calls[strings.TrimSpace(message.ToolCallID)]; key != "" {
			completed[key] = struct{}{}
		}
	}
	return completed
}

func toolCallKeysByID(messages []model.Message) map[string]string {
	calls := make(map[string]string)
	for _, message := range messages {
		if message.Role != model.RoleAssistant {
			continue
		}
		for _, call := range message.ToolCalls {
			id, key := strings.TrimSpace(call.ID), strings.TrimSpace(call.ToolKey)
			if id != "" && key != "" {
				calls[id] = key
			}
		}
	}
	return calls
}

func toolResultRejectedOrRetryable(content string) bool {
	var payload struct {
		OK        *bool  `json:"ok"`
		Retryable bool   `json:"retryable"`
		Status    string `json:"status"`
	}
	if !json.Valid([]byte(content)) {
		return true
	}
	// A committed read may legitimately return a JSON list or scalar. Only an
	// object can carry the optional rejection envelope; do not invent failure
	// merely because valid business data is not an object.
	if !strings.HasPrefix(strings.TrimSpace(content), "{") {
		return false
	}
	if json.Unmarshal([]byte(content), &payload) != nil {
		return true
	}
	return strings.TrimSpace(payload.Status) == "rejected" ||
		(payload.OK != nil && !*payload.OK) || payload.Retryable
}

func (runner *Runner) correctRequiredToolCompletion(
	ctx context.Context, snapshot kernel.Snapshot, state runState, missing []string,
) (kernel.Snapshot, error) {
	state.BlockedToolKeys = normalizedToolKeys(append(
		state.BlockedToolKeys,
		toolKeysExcept(state.ToolKeys, missing)...,
	))
	state.RequireToolCall = true
	guidance := "Completion rejected because these required Tools have not completed successfully: " +
		strings.Join(missing, ", ") + ". All other Tools are now unavailable. " +
		"Use the successful Tool results already present in the transcript and call a missing required Tool next. " +
		"The previous response was not delivered to the user; do not repeat it as the answer."
	state.Messages = withSystemGuidance(state.Messages, guidance)
	return runner.commitRunningStep(ctx, snapshot, state, snapshot.Checkpoint, nil, "agent.completion_corrected", strings.Join(missing, ","))
}

func toolKeysExcept(toolKeys []string, keep []string) []string {
	kept := make(map[string]struct{}, len(keep))
	for _, key := range keep {
		kept[strings.TrimSpace(key)] = struct{}{}
	}
	excluded := make([]string, 0, len(toolKeys))
	for _, key := range toolKeys {
		key = strings.TrimSpace(key)
		if _, ok := kept[key]; key != "" && !ok {
			excluded = append(excluded, key)
		}
	}
	return excluded
}

func withSystemGuidance(messages []model.Message, guidance string) []model.Message {
	for index := range messages {
		if messages[index].Role == model.RoleSystem {
			messages[index].Content = model.TextParts(strings.TrimSpace(model.TextValue(messages[index].Content)) + "\n\n" + guidance)
			return messages
		}
	}
	return append([]model.Message{{Role: model.RoleSystem, Content: model.TextParts(guidance)}}, messages...)
}

func withRepeatedToolGuidance(messages []model.Message, toolKeys []string) []model.Message {
	guidance := "These exact Tool calls have already returned the same successful results twice: " +
		strings.Join(toolKeys, ", ") + ". " +
		"Do not repeat them now; continue from the existing results, choose a different action, or answer the user."
	return withSystemGuidance(messages, guidance)
}

func withBlockedToolGuidance(messages []model.Message, toolKeys []string) []model.Message {
	guidance := "These Tools are no longer available for this run: " +
		strings.Join(toolKeys, ", ") + ". Continue now using only the remaining Tools."
	return withSystemGuidance(messages, guidance)
}

func normalizedToolKeys(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, duplicate := seen[value]; duplicate {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
