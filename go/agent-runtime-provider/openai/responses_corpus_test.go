package openai

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-provider/internal/providerhttp"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/model"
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
		Raw                                   string
		Frames                                []string
		Tools                                 []corpusTool
		Calls                                 int
		Reject, Refused                       bool
		Output                                json.RawMessage
		Envelope                              map[string]any
	}
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("empty corpus")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			wire := tc.Raw
			if tc.Frames != nil {
				wire = "data: " + strings.Join(tc.Frames, "\n\ndata: ") + "\n\n"
			} else if wire == "" {
				envelope := map[string]any{"id": "resp-corpus", "object": "response", "status": "completed", "output": tc.Output}
				for k, v := range tc.Envelope {
					envelope[k] = v
				}
				data, err := json.Marshal(envelope)
				if err != nil {
					t.Fatal(err)
				}
				wire = string(data)
			}
			names := map[string]string{"example": "corpus/tool"}
			resp := &http.Response{Body: io.NopCloser(strings.NewReader(wire))}
			var out model.Response
			var err error
			if tc.Frames != nil {
				terminal := 0
				out, err = readResponsesStream(resp, names, model.Request{}, func(e model.StreamEvent) error {
					if e.ResponseID != "" {
						terminal++
					}
					return nil
				})
				if err != nil && terminal != 0 || err == nil && terminal != 1 {
					t.Fatalf("terminal count=%d err=%v", terminal, err)
				}
			} else {
				var body responseBody
				if err = providerhttp.ReadJSON(resp, &body); err == nil {
					out, err = decodeResponse(body, names, false)
				}
			}
			text, refused := out.Content, out.Refused
			var calls []corpusTool
			for _, c := range out.ToolCalls {
				calls = append(calls, corpusTool{c.ID, c.Name, string(c.Arguments)})
			}
			if out.Continue {
				t.Fatal("unexpected continuation")
			}
			if err == nil && out.ResponseID != "resp-corpus" {
				t.Fatalf("response identity changed: %q", out.ResponseID)
			}
			category, stop := "none", "end_turn"
			switch {
			case errors.Is(err, ErrIncomplete):
				category, stop = "incomplete_output", "not_deliverable"
			case errors.Is(err, ErrUnsupported), errors.Is(err, providerhttp.ErrProtocol):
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
