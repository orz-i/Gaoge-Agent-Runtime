package transport

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"
)

// StopReason describes the consumer-visible disposition, not a fabricated
// OpenAI wire field. In particular a commentary + tool turn is never final.
type corpusTool struct{ ID, Name, Arguments string }

func TestSharedResponsesCorpus(t *testing.T) {
	data, err := os.ReadFile("testdata/responses-corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Text, ErrorCategory, StopReason string
		Tools                                 []corpusTool
		Calls                                 int
		Reject, Refused                       bool
		Output                                json.RawMessage
	}
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("empty corpus")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var items []any
			if err := json.Unmarshal(tc.Output, &items); err != nil {
				t.Fatal(err)
			}
			out, err := buildGenerateOutputFromParsedForAdapter(EndpointResponses, AdapterOpenAIResponses, map[string]any{"id": "resp-corpus", "object": "response", "status": "completed", "output": items}, false)
			var text string
			var refused bool
			var calls []corpusTool
			if out != nil {
				text, refused = out.Text, out.Refused
				for _, c := range out.ToolCalls {
					calls = append(calls, corpusTool{c.ToolCallID, c.ToolName, c.ArgumentsJSON})
				}
			}
			if err == nil && out == nil {
				t.Fatal("missing response")
			}
			category, stop := "none", "end_turn"
			switch {
			case errors.Is(err, errInvalidResponsesPhase):
				category, stop = "invalid_output", "not_deliverable"
			case err != nil:
				t.Fatalf("unexpected error class: %v", err)
			case refused:
				stop = "refusal"
			case len(calls) != 0:
				stop = "tool_calls"
			}
			if category != tc.ErrorCategory || stop != tc.StopReason || (err != nil) != tc.Reject ||
				text != tc.Text || refused != tc.Refused || len(calls) != tc.Calls || !slices.Equal(calls, tc.Tools) {
				t.Fatalf("category=%s stop=%s text=%q refused=%v tools=%+v error=%v", category, stop, text, refused, calls, err)
			}
		})
	}
}
