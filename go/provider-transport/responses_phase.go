package transport

import (
	"encoding/json"
	"errors"
	"strings"
)

var (
	errInvalidResponsesPhase     = errors.New("invalid or ambiguous Responses message phase")
	errInvalidResponsesEnvelope  = errors.New("invalid Responses completion envelope")
	errIncompleteResponsesOutput = errors.New("incomplete Responses output")
)

// Compatible endpoints may omit a status; an explicit terminal receipt
// cannot authorize delivery when it also declares failure or truncation.
func validateResponsesCompletion(envelope map[string]any) error {
	if status, present := envelope["status"]; present && status != "completed" {
		if status == "incomplete" {
			return errIncompleteResponsesOutput
		}
		return errInvalidResponsesEnvelope
	}
	if envelope["error"] != nil || envelope["incomplete_details"] != nil {
		return errInvalidResponsesEnvelope
	}
	return nil
}

// The standard Responses function_call has three required physical fields.
// Run this only on final OpenAI output items, never on incremental tool deltas
// or vendor-specific custom tools. In particular, an omitted arguments string
// is not evidence of a valid no-argument call; the latter has an explicit "{}".
func validateNativeResponsesCalls(items []any) error {
	for _, raw := range items {
		item := asMap(raw)
		if item["type"] != "function_call" {
			continue
		}
		callID, _ := item["call_id"].(string)
		name, _ := item["name"].(string)
		arguments, _ := item["arguments"].(string)
		if callID == "" || strings.TrimSpace(callID) != callID || name == "" || strings.TrimSpace(name) != name ||
			!strings.HasPrefix(strings.TrimSpace(arguments), "{") || !json.Valid([]byte(arguments)) {
			return errInvalidResponsesEnvelope
		}
	}
	return nil
}

func emptyResponsesResult(out *GenerateOutput) bool {
	return out.Text == "" && len(out.ToolCalls) == 0 && len(out.ServerToolCalls) == 0 && len(out.GeneratedImages) == 0
}

// Missing/null phases retain the existing compatible-endpoint projection.
// Once phase is explicit, commentary is intermediate and cannot certify a final.
func projectResponsesPhase(items []any) (string, bool, bool, error) {
	var commentary strings.Builder
	var final string
	var phased, legacy, legacyText, hasFinal, hasCall, hasHostedCall, refused bool
	for _, raw := range items {
		item := asMap(raw)
		kind := getString(item["type"])
		if isResponsesClientToolCallType(kind) {
			if status, present := item["status"]; present && status != "completed" {
				return "", false, false, errInvalidResponsesPhase
			}
			hasCall = true
			continue
		}
		if kind != "message" {
			hasHostedCall = hasHostedCall || isResponsesServerToolCallItem(item)
			continue
		}
		phase, explicit, err := responsesMessagePhase(item)
		if err != nil {
			return "", false, false, err
		}
		for _, rawPart := range asSlice(item["content"]) {
			if getString(asMap(rawPart)["type"]) == "refusal" {
				refused = true
			}
		}
		// Missing phase changes projection, not who may author a completed
		// response. Missing role/status remain allowed on compatible endpoints.
		if role, present := item["role"]; present && role != "assistant" {
			return "", false, false, errInvalidResponsesPhase
		}
		if status, present := item["status"]; present && status != "completed" {
			return "", false, false, errInvalidResponsesPhase
		}
		text, err := responsesPhaseMessageText(item)
		if err != nil {
			return "", explicit, refused, err
		}
		if !explicit {
			legacy = true
			legacyText = legacyText || text != ""
			continue
		}
		phased = true
		switch phase {
		case "commentary":
			if hasFinal {
				return "", false, false, errInvalidResponsesPhase
			}
			commentary.WriteString(text)
		case "final_answer":
			if hasFinal {
				return "", false, false, errInvalidResponsesPhase
			}
			hasFinal = true
			final = text
		}
	}
	if !phased {
		// A physical empty message cannot be replaced by a top-level text
		// shortcut. An empty tool step, however, is not an empty answer.
		if refused && hasCall || legacy && !legacyText && !hasCall && !hasHostedCall {
			return "", false, refused, errInvalidResponsesPhase
		}
		return "", false, refused, nil
	}
	// Refusal is global across phases, even when final content is valid JSON.
	if legacy || (refused && hasCall) || (hasFinal && hasCall) || (!hasFinal && !hasCall) {
		return "", true, refused, errInvalidResponsesPhase
	}
	if hasFinal {
		if final == "" {
			return "", true, refused, errInvalidResponsesPhase
		}
		return final, true, refused, nil
	}
	return commentary.String(), true, refused, nil
}

func responsesMessagePhase(item map[string]any) (string, bool, error) {
	raw, present := item["phase"]
	if !present || raw == nil {
		return "", false, nil
	}
	phase, ok := raw.(string)
	if !ok || (phase != "commentary" && phase != "final_answer") {
		return "", true, errInvalidResponsesPhase
	}
	return phase, true, nil
}

func rememberResponsesPhase(result *GenerateOutput, item map[string]any, index int) error {
	if getString(item["type"]) != "message" {
		return nil
	}
	phase, _, err := responsesMessagePhase(item)
	if err != nil {
		return err
	}
	if result.responsesPhases == nil {
		result.responsesPhases = map[int]string{}
		result.responsesItemPhases = map[string]string{}
		result.responsesItemIndexes = map[string]int{}
		result.responsesIndexIDs = map[int]string{}
	}
	if prior, present := result.responsesPhases[index]; present && prior != phase {
		return errInvalidResponsesPhase
	}
	if id := getString(item["id"]); id != "" {
		if prior, present := result.responsesItemPhases[id]; present && prior != phase {
			return errInvalidResponsesPhase
		}
		if prior, present := result.responsesItemIndexes[id]; present && prior != index {
			return errInvalidResponsesPhase
		}
		if prior, present := result.responsesIndexIDs[index]; present && prior != id {
			return errInvalidResponsesPhase
		}
		result.responsesIndexIDs[index] = id
		result.responsesItemPhases[id] = phase
		result.responsesItemIndexes[id] = index
	}
	result.responsesPhases[index] = phase
	return nil
}

func responsesEventPhase(result *GenerateOutput, event map[string]any) (string, error) {
	if id := getString(event["item_id"]); id != "" {
		if phase, present := result.responsesItemPhases[id]; present {
			if _, err := responsesTextPartKey(result, event); err != nil {
				return "", err
			}
			return phase, nil
		}
		return "pending", nil
	}
	index, err := streamIndexField(event, "output_index")
	if err != nil {
		return "", err
	}
	phase, known := result.responsesPhases[index]
	if !known {
		return "pending", nil
	}
	return phase, nil
}

func responsesPhaseMessageText(item map[string]any) (string, error) {
	parts, ok := item["content"].([]any)
	if !ok || parts == nil {
		return "", errInvalidResponsesPhase
	}
	var text strings.Builder
	for _, raw := range parts {
		part := asMap(raw)
		var key string
		switch getString(part["type"]) {
		case "output_text":
			key = "text"
		case "refusal":
			key = "refusal"
		default:
			return "", errInvalidResponsesPhase
		}
		value, ok := part[key].(string)
		if !ok || (key == "refusal" && value == "") {
			return "", errInvalidResponsesPhase
		}
		text.WriteString(value)
	}
	return text.String(), nil
}

func responsesTextPartKey(result *GenerateOutput, event map[string]any) ([2]int, error) {
	index, err := streamIndexField(event, "output_index")
	if err != nil {
		return [2]int{}, err
	}
	if id := getString(event["item_id"]); id != "" {
		if known, ok := result.responsesItemIndexes[id]; ok {
			if _, present := event["output_index"]; present && index != known {
				return [2]int{}, errInvalidResponsesPhase
			}
			index = known
		}
	}
	content, err := streamIndexField(event, "content_index")
	if err != nil {
		return [2]int{}, err
	}
	return [2]int{index, content}, nil
}
