package main

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestOperationBuilders(t *testing.T) {
	var paths contractPaths
	if err := yaml.Unmarshal([]byte("/turns/{turnID}/items/{itemID}: {get: {operationId: getItem}}"), &paths); err != nil {
		t.Fatal(err)
	}
	ts, err := operationBuilders(paths)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"getItem: (turnID: string, itemID: string)", `method: "GET"`, `"/turns/" + encodeURIComponent(turnID) + "/items/" + encodeURIComponent(itemID)`} {
		if !strings.Contains(ts, part) {
			t.Errorf("missing %q in generated operation: %s", part, ts)
		}
	}
}

func TestOperationBuildersRejectAmbiguousContracts(t *testing.T) {
	for _, raw := range []string{
		"{}",
		"/a: {}",
		"/a: {get: {}}",
		"/a: {get: {operationId: getItem}, post: {operationId: getItem}}",
		"/a: {custom: {operationId: getItem}}",
		"/a/{id}/{id}: {get: {operationId: getItem}}",
		"/a/{id}/mixed-{id}: {get: {operationId: getItem}}",
	} {
		var paths contractPaths
		if err := yaml.Unmarshal([]byte(raw), &paths); err != nil {
			t.Fatal(err)
		}
		if _, err := operationBuilders(paths); err == nil {
			t.Errorf("accepted ambiguous contract: %s", raw)
		}
	}
}
