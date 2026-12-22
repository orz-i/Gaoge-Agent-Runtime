package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckRejectsMissingTSOperation(t *testing.T) {
	root := t.TempDir()
	contract := "contracts/agent-runtime/v1/openapi.yaml"
	src := "ts/agent-runtime-client/src"
	for _, f := range []string{contract, src + "/types.gen.ts", src + "/operations.gen.ts"} {
		data, err := os.ReadFile(filepath.Join("../../../..", f))
		if err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(root, f)
		if err = os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(dest, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	generate(root, true)
	file := filepath.Join(root, src, "operations.gen.ts")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var trimmed bytes.Buffer
	removed := 0
	for l := range strings.SplitAfterSeq(string(data), "\n") {
		if strings.HasPrefix(l, "  getHarnessTurn:") {
			removed++
			continue
		}
		trimmed.WriteString(l)
	}
	if removed != 1 {
		t.Fatalf("removed %d operations", removed)
	}
	if err := os.WriteFile(file, trimmed.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if got := recover(); got != "operations.gen.ts is stale: go run ./go/agent-runtime-http/internal/contractgen" {
			t.Fatalf("missing operation: got %v", got)
		}
	}()
	generate(root, true)
}
