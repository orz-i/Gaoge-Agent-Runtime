package openai

import (
	"encoding/json"
	"os"
	"testing"
)

func TestSharedResponsesCorpus(t *testing.T) {
	data, err := os.ReadFile("testdata/responses-corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Text      string
		Reject, Refused bool
		Output          json.RawMessage
	}
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("empty corpus")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var items []json.RawMessage
			if err := json.Unmarshal(tc.Output, &items); err != nil {
				t.Fatal(err)
			}
			out, err := projectOutput(items)
			if (err != nil) != tc.Reject {
				t.Fatalf("reject=%v error=%v", tc.Reject, err)
			}
			if err == nil && (out.content != tc.Text || out.refused != tc.Refused) {
				t.Fatalf("text=%q refused=%v", out.content, out.refused)
			}
		})
	}
}
