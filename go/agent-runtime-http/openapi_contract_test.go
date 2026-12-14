package http

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	stdhttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

type openAPIMethod struct {
	OperationID string `yaml:"operationId"`
	RequestBody struct {
		MaxBytes int64 `yaml:"x-max-request-body-bytes"`
	} `yaml:"requestBody"`
	Responses map[string]openAPIResponse `yaml:"responses"`
}

type openAPIPaths map[string]map[string]openAPIMethod

type openAPIRef struct {
	Ref string `yaml:"$ref"`
}

type openAPIResponse struct {
	Ref     string `yaml:"$ref"`
	Content map[string]struct {
		Schema      openAPIRef `yaml:"schema"`
		EventSchema openAPIRef `yaml:"x-event-schema"`
	} `yaml:"content"`
}

type openAPIDocument struct {
	Paths      openAPIPaths `yaml:"paths"`
	Components struct {
		Responses map[string]openAPIResponse `yaml:"responses"`
		Schemas   map[string]any             `yaml:"schemas"`
	} `yaml:"components"`
}

// Fixtures and live responses all use the same immutable OpenAPI document.
var loadOpenAPI = sync.OnceValues(func() (openAPIDocument, error) {
	var doc openAPIDocument
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "agent-runtime", "v1", "openapi.yaml"))
	if err == nil {
		err = yaml.Unmarshal(raw, &doc)
	}
	return doc, err
})

func readOpenAPI(t *testing.T) openAPIDocument {
	t.Helper()
	document, err := loadOpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	return document
}

// OpenAPIRequests exercises the mounted modules from the external test package.
// Select the contract by the actual method, templated path, status and media type.
func OpenAPIRequests(t *testing.T, router stdhttp.Handler) func(string, string, string, int) []byte {
	t.Helper()
	doc := readOpenAPI(t)
	routes := stdhttp.NewServeMux()
	operations := map[string]openAPIMethod{}
	uncovered := map[string]bool{}
	for path, methods := range doc.Paths {
		for method, op := range methods {
			pattern := strings.ToUpper(method) + " " + path
			routes.Handle(pattern, router)
			operations[pattern] = op
			uncovered[pattern] = true
		}
	}
	t.Cleanup(func() {
		if len(uncovered) != 0 && !t.Failed() {
			t.Errorf("missing successful HTTP responses for %v", uncovered)
		}
	})
	return func(method, path, body string, want int) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		handler, pattern := routes.Handler(req)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if pattern == "" || rec.Code != want || ctx.Err() != nil {
			t.Fatalf("%s %s: got HTTP %d, want %d (context %v): %s", method, path, rec.Code, want, ctx.Err(), rec.Body)
		}
		op := operations[pattern]
		response, ok := op.Responses[strconv.Itoa(rec.Code)]
		if rec.Code >= 400 && !ok {
			response = op.Responses["default"]
		}
		if response.Ref != "" {
			response = doc.Components.Responses[strings.TrimPrefix(response.Ref, "#/components/responses/")]
		}
		response.validate(t, op.OperationID, rec)
		if rec.Code >= 200 && rec.Code < 300 {
			delete(uncovered, pattern)
		}
		return rec.Body.Bytes()
	}
}

func (response openAPIResponse) validate(t *testing.T, operation string, rec *httptest.ResponseRecorder) {
	t.Helper()
	media, _, _ := strings.Cut(rec.Header().Get("Content-Type"), ";")
	content := response.Content[media]
	ref := content.Schema.Ref
	if media == "text/event-stream" {
		ref = content.EventSchema.Ref
	}
	name, ok := strings.CutPrefix(ref, "#/components/schemas/")
	if !ok {
		t.Fatalf("%s: no response schema for HTTP %d %q", operation, rec.Code, media)
	}
	validator := wireSchema(t, name)
	check := func(data []byte) {
		t.Helper()
		if err := validator.Validate(data); err != nil {
			t.Errorf("%s violates %s: %v", operation, name, err)
		}
	}
	if media != "text/event-stream" {
		check(rec.Body.Bytes())
		return
	}
	// Both streams emit a single JSON data line per SSE event.
	count := 0
	for line := range bytes.Lines(rec.Body.Bytes()) {
		if data, found := bytes.CutPrefix(line, []byte("data:")); found {
			check(data)
			count++
		}
	}
	if count == 0 {
		t.Errorf("%s: empty event stream", operation)
	}
}

func TestOpenAPIStrictJSONBodyLimitsAnd413Responses(t *testing.T) {
	document := readOpenAPI(t)
	if _, exists := document.Components.Responses["RequestBodyTooLarge"]; !exists {
		t.Fatal("missing reusable HTTP 413 contract response")
	}
	for _, methods := range document.Paths {
		post, ok := methods["post"]
		if !ok {
			continue
		}
		if post.RequestBody.MaxBytes != maxStrictJSONBodyBytes || post.Responses["413"].Ref != "#/components/responses/RequestBodyTooLarge" {
			t.Errorf("invalid strict JSON contract: operation=%s maxBytes=%d response=%v",
				post.OperationID, post.RequestBody.MaxBytes, post.Responses["413"])
		}
	}
}

func TestOpenAPIHarnessTurnSnapshot(t *testing.T) {
	schema := wireSchema(t, "HarnessTurnSnapshot")
	const snapshot = `{
		"turn":{"id":"t","hostTurn":{"kind":"turn","id":"1"},"status":"waiting_input","revision":1,
			"createdAt":"2026-12-12T00:00:00Z","updatedAt":"2026-12-12T00:00:01Z"},
		"invocations":[],"items":[],"interactions":[{
			"id":"i","turnID":"t","invocationID":"inv","key":"review","kind":"input","schema":{},
			"status":"waiting","revision":1,"createdAt":"2026-12-12T00:00:00Z","updatedAt":"2026-12-12T00:00:01Z"%s}],
		"subtasks":[{"id":"task-1","kind":"delegation","goal":"inspect","usageKnown":false,"status":%q}]%s}`
	const refs = `,"applicationRef":{"kind":"app","id":"a"},"artifactRefs":[{"kind":"document","id":"d"}]`
	for _, status := range []string{
		"queued", "running", "waiting_input", "waiting_budget", "paused_budget", "paused_user", "completed", "failed", "cancelled",
	} {
		if err := schema.Validate([]byte(fmt.Sprintf(snapshot, refs, status, ""))); err != nil {
			t.Errorf("valid snapshot with subtask status %q rejected: %v", status, err)
		}
	}
	for _, tc := range []struct{ refs, status, output string }{
		{"", "created", ""}, {"", "waiting", ""}, {"", "paused", ""},
		{`,"artifactRefs":null`, "running", ""}, {`,"applicationRef":{}`, "running", ""},
		{`,"executionRefID":"private"`, "running", ""}, {"", "running", `,"session":{}`},
		{"", "running", `,"output":null`},
	} {
		if err := schema.Validate([]byte(fmt.Sprintf(snapshot, tc.refs, tc.status, tc.output))); err == nil {
			t.Errorf("invalid snapshot accepted: %+v", tc)
		}
	}
}

func TestOpenAPIExposesTargetRuntimeAndHarnessResources(t *testing.T) {
	t.Parallel()
	document := readOpenAPI(t)
	operations := openAPIOperations(document.Paths)
	expected := []string{
		"get /harness/turns/{turnID}",
		"get /harness/turns/{turnID}/feed",
		"get /harness/turns/{turnID}/items",
		"get /harness/turns/{turnID}/state",
		"get /runs/{runID}",
		"get /runs/{runID}/events",
		"get /runs/{runID}/feed",
		"post /agent-runs",
		"post /harness/turns/{turnID}/allowance",
		"post /harness/turns/{turnID}/approval",
		"post /harness/turns/{turnID}/interactions/{interactionID}",
		"post /harness/turns/{turnID}/pause",
		"post /harness/turns/{turnID}/resume",
		"post /harness/turns/{turnID}/subtasks",
		"post /harness/turns/{turnID}/subtasks/{subtaskID}/approval",
		"post /harness/turns/{turnID}/subtasks/{subtaskID}/cancel",
		"post /runs/{runID}/cancel",
	}
	if !reflect.DeepEqual(operations, expected) {
		t.Fatalf("OpenAPI operations = %#v, want %#v", operations, expected)
	}
	assertCapabilityFragments(t, document.Paths)
	raw := readWireContract(t, "openapi.yaml")
	for _, marker := range []string{
		"runfeed.cursor_expired",
		"X-Run-Feed-Head",
		"harness.feed_cursor_expired",
		"X-Harness-Feed-Head",
		"HarnessTurnSnapshot",
	} {
		if !bytes.Contains(raw, []byte(marker)) {
			t.Fatalf("OpenAPI missing formal recovery/Harness marker %q", marker)
		}
	}
	if bytes.Contains(raw, []byte("executionMode")) || bytes.Contains(raw, []byte("auto, direct, plan")) {
		t.Fatal("OpenAPI revived removed Agent execution modes")
	}
}

type capabilityFragment struct {
	Capability string `json:"capability"`
	Operations []struct {
		Method      string `json:"method"`
		Path        string `json:"path"`
		OperationID string `json:"operationId"`
	} `json:"operations"`
}

func assertCapabilityFragments(t *testing.T, paths openAPIPaths) {
	t.Helper()
	fragmentFS := os.DirFS(filepath.Join("..", "..", "contracts", "agent-runtime", "v1", "capabilities"))
	fragmentNames := []string{"core.json", "agent.json", "harness.json"}
	actual := make([]string, 0)
	seenCapabilities := map[string]struct{}{}
	for _, fragmentName := range fragmentNames {
		fragment := readCapabilityFragment(t, fragmentFS, fragmentName)
		registerCapabilityFragment(t, seenCapabilities, fragment)
		actual = append(actual, validateCapabilityOperations(t, paths, fragment)...)
	}
	sort.Strings(actual)
	if !reflect.DeepEqual(actual, openAPIOperations(paths)) {
		t.Fatalf("capability fragments = %#v, OpenAPI = %#v", actual, openAPIOperations(paths))
	}
}

func readCapabilityFragment(t *testing.T, fragmentFS fs.FS, name string) capabilityFragment {
	t.Helper()
	raw, err := fs.ReadFile(fragmentFS, name)
	if err != nil {
		t.Fatalf("read capability fragment %s: %v", name, err)
	}
	var fragment capabilityFragment
	if err = json.Unmarshal(raw, &fragment); err != nil || fragment.Capability == "" || len(fragment.Operations) == 0 {
		t.Fatalf("invalid capability fragment %s: %v", name, err)
	}
	return fragment
}

func registerCapabilityFragment(t *testing.T, seen map[string]struct{}, fragment capabilityFragment) {
	t.Helper()
	if _, duplicate := seen[fragment.Capability]; duplicate {
		t.Fatalf("duplicate capability fragment %s", fragment.Capability)
	}
	seen[fragment.Capability] = struct{}{}
}

func validateCapabilityOperations(t *testing.T, paths openAPIPaths, fragment capabilityFragment) []string {
	t.Helper()
	result := make([]string, 0, len(fragment.Operations))
	for _, operation := range fragment.Operations {
		pathMethods, ok := paths[operation.Path]
		if !ok || pathMethods[operation.Method].OperationID != operation.OperationID {
			t.Fatalf("fragment operation missing from OpenAPI: %#v", operation)
		}
		result = append(result, operation.Method+" "+operation.Path)
	}
	return result
}

func openAPIOperations(paths openAPIPaths) []string {
	result := make([]string, 0)
	for path, methods := range paths {
		for method := range methods {
			result = append(result, method+" "+path)
		}
	}
	sort.Strings(result)
	return result
}
