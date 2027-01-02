package transport

import (
	"maps"
	"reflect"
	"strings"
)

// Keep provisional evidence separate from GenerateOutput. A partial stream
// cannot create a dispatchable call, replay payload, or completion receipt.
type responsesStream struct {
	id          string
	added, done map[int]map[string]any
	arguments   map[int]*streamArguments
	content     map[[2]int]map[string]any
	final       map[string]any
	size        int
}

type streamArguments struct {
	id    string
	delta strings.Builder
	done  string
}

func newResponsesStream() *responsesStream {
	return &responsesStream{
		added: make(map[int]map[string]any), done: make(map[int]map[string]any),
		arguments: make(map[int]*streamArguments), content: make(map[[2]int]map[string]any),
	}
}

func (s *responsesStream) observe(event string, frame map[string]any, size int) error {
	kind, _ := frame["type"].(string)
	if kind == "" || kind != strings.TrimSpace(kind) || event != "" && event != kind || s.final != nil {
		return errInvalidResponsesEnvelope
	}
	if _, alias := frame["tool_calls"]; alias {
		return errInvalidResponsesEnvelope
	}
	hadOwner := s.id != ""
	if id, present := frame["response_id"]; present {
		if !physicalIdentity(id) || s.id != "" && s.id != id {
			return errInvalidResponsesEnvelope
		}
		s.id = id.(string)
	}
	switch kind {
	case "response.created", "response.in_progress", "response.completed":
		r := asMap(frame["response"])
		if frame["error"] != nil || frame["incomplete_details"] != nil || !validResponseOwner(r) || s.id != "" && r["id"] != s.id {
			return errInvalidResponsesEnvelope
		}
		if kind == "response.completed" {
			if err := s.reconcile(asSlice(r["output"])); err != nil {
				return err
			}
			s.final = frame
			return nil
		}
		if kind == "response.created" && hadOwner {
			return errInvalidResponsesEnvelope
		}
		if status, ok := r["status"]; ok && status != "in_progress" && (kind != "response.created" || status != "queued") {
			return errInvalidResponsesEnvelope
		}
		s.id = r["id"].(string)
		return nil
	case "response.output_item.added", "response.output_item.done", "response.function_call_arguments.delta", "response.function_call_arguments.done",
		"response.output_text.done", "response.refusal.done", "response.content_part.done":
	case "response.output_text.delta", "response.refusal.delta", "response.reasoning_summary_text.delta":
		if _, ok := frame["delta"].(string); !ok {
			return errInvalidResponsesEnvelope
		}
		return nil
	case "response.output_item.in_progress", "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
		return errInvalidResponsesEnvelope
	default:
		return nil
	}
	// Only retained evidence consumes this bounded budget.
	s.size += size
	index, err := streamIndex(frame["output_index"])
	if err != nil || index >= 1024 || s.size > 8<<20 {
		return errInvalidResponsesEnvelope
	}
	if kind == "response.output_item.added" || kind == "response.output_item.done" {
		item := asMap(frame["item"])
		if len(item) == 0 || s.done[index] != nil {
			return errInvalidResponsesEnvelope
		}
		if kind == "response.output_item.done" {
			s.done[index] = item
			return nil
		}
		status, present := item["status"]
		if s.added[index] != nil || present && status != "in_progress" && status != "completed" ||
			!physicalIdentity(item["id"]) && !isResponsesServerToolCallItem(AdapterOpenAIResponses, item) {
			return errInvalidResponsesEnvelope
		}
		s.added[index] = item
		return nil
	}
	if !physicalIdentity(frame["item_id"]) {
		return errInvalidResponsesEnvelope
	}
	id := frame["item_id"].(string)
	if strings.HasPrefix(kind, "response.function_call_arguments.") {
		a := s.arguments[index]
		if a == nil {
			a = &streamArguments{id: id}
			s.arguments[index] = a
		}
		if a.id != id || a.done != "" || s.done[index] != nil {
			return errInvalidResponsesEnvelope
		}
		if kind == "response.function_call_arguments.done" {
			a.done, _ = frame["arguments"].(string)
			if a.done == "" {
				return errInvalidResponsesEnvelope
			}
		} else {
			delta, ok := frame["delta"].(string)
			if !ok {
				return errInvalidResponsesEnvelope
			}
			a.delta.WriteString(delta)
		}
		return nil
	}
	part, err := streamIndex(frame["content_index"])
	if err != nil || part >= 1024 {
		return errInvalidResponsesEnvelope
	}
	key := [2]int{index, part}
	evidence := s.content[key]
	if evidence == nil {
		evidence = map[string]any{"id": id}
		s.content[key] = evidence
	}
	if evidence["id"] != id || evidence[kind] != nil {
		return errInvalidResponsesEnvelope
	}
	evidence[kind] = frame
	return nil
}

func (s *responsesStream) reconcile(items []any) error {
	for _, evidence := range []map[int]map[string]any{s.done, s.added} {
		for i := range evidence {
			if i >= len(items) {
				return errInvalidResponsesEnvelope
			}
		}
	}
	for i, raw := range items {
		item := asMap(raw)
		if added := s.added[i]; added != nil {
			if added["status"] == "completed" {
				if !sameCompletedItem(added, item) {
					return errInvalidResponsesEnvelope
				}
			} else {
				for _, field := range []string{"id", "type", "name", "call_id", "phase"} {
					if !reflect.DeepEqual(added[field], item[field]) {
						return errInvalidResponsesEnvelope
					}
				}
				if added["type"] == "message" && added["role"] != "assistant" {
					return errInvalidResponsesEnvelope
				}
			}
		}
		if done := s.done[i]; done != nil && !sameCompletedItem(done, item) {
			return errInvalidResponsesEnvelope
		}
	}
	for i, a := range s.arguments {
		if i >= len(items) {
			return errInvalidResponsesEnvelope
		}
		item := asMap(items[i])
		args, _ := item["arguments"].(string)
		if item["type"] != "function_call" || item["id"] != a.id ||
			a.done != "" && a.done != args || !strings.HasPrefix(args, a.delta.String()) {
			return errInvalidResponsesEnvelope
		}
	}
	for key, evidence := range s.content {
		i, j := key[0], key[1]
		if i >= len(items) {
			return errInvalidResponsesEnvelope
		}
		item := asMap(items[i])
		parts := asSlice(item["content"])
		if item["type"] != "message" || !reflect.DeepEqual(item["id"], evidence["id"]) || j >= len(parts) {
			return errInvalidResponsesEnvelope
		}
		part := asMap(parts[j])
		for kind, raw := range evidence {
			frame := asMap(raw)
			switch kind {
			case "response.output_text.done":
				if part["type"] != "output_text" || !reflect.DeepEqual(frame["text"], part["text"]) {
					return errInvalidResponsesEnvelope
				}
			case "response.refusal.done":
				if part["type"] != "refusal" || !reflect.DeepEqual(frame["refusal"], part["refusal"]) {
					return errInvalidResponsesEnvelope
				}
			case "response.content_part.done":
				if !reflect.DeepEqual(frame["part"], part) {
					return errInvalidResponsesEnvelope
				}
			}
		}
	}
	return nil
}

func sameCompletedItem(done, final map[string]any) bool {
	a, b := maps.Clone(done), maps.Clone(final)
	for _, item := range []map[string]any{a, b} {
		if status, ok := item["status"]; ok && status != "completed" {
			return false
		}
		delete(item, "status")
	}
	// Reasoning may be re-encrypted in the terminal envelope. The completed
	// item owns the replay ciphertext; all other data must still agree.
	if a["type"] == "reasoning" && b["type"] == "reasoning" {
		delete(a, "encrypted_content")
		delete(b, "encrypted_content")
		if cipher, ok := done["encrypted_content"].(string); ok && cipher != "" {
			final["encrypted_content"] = cipher
		}
	}
	return reflect.DeepEqual(a, b)
}
