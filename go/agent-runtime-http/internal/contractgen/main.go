// Command contractgen emits the edge client's types from the public OpenAPI.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

func main() {
	_, source, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../.."))
	check := len(os.Args) > 1
	if check && (len(os.Args) != 2 || os.Args[1] != "-check") {
		panic("usage: contractgen [-check]")
	}
	generate(root, check)
}

func generate(root string, check bool) {
	raw, err := os.ReadFile(filepath.Join(root, "contracts/agent-runtime/v1/openapi.yaml"))
	must(err)
	var doc struct {
		Paths      contractPaths `yaml:"paths"`
		Components struct {
			Schemas map[string]map[string]any `yaml:"schemas"`
		} `yaml:"components"`
	}
	must(yaml.Unmarshal(raw, &doc))
	var out strings.Builder
	out.WriteString("// Code generated from contracts/agent-runtime/v1/openapi.yaml; DO NOT EDIT.\n")
	schemas := doc.Components.Schemas
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		fmt.Fprintf(&out, "export type %s = %s;\n", typeName(name, schemas), ts(schemas[name], schemas))
	}
	out.WriteString("export type RuntimeKind = RunDTO[\"kind\"];\nexport type RunStatus = RunDTO[\"status\"];\n")
	src := filepath.Join(root, "ts/agent-runtime-client/src")
	operations, err := operationBuilders(doc.Paths)
	must(err)
	for _, file := range []struct{ name, contents string }{
		{"types.gen.ts", out.String()}, {"operations.gen.ts", operations},
	} {
		path := filepath.Join(src, file.name)
		if check {
			current, err := os.ReadFile(path)
			must(err)
			if !bytes.Equal(current, []byte(file.contents)) {
				panic(file.name + " is stale: go run ./go/agent-runtime-http/internal/contractgen")
			}
		} else {
			must(os.WriteFile(path, []byte(file.contents), 0644))
		}
	}
}

func typeName(name string, schemas map[string]map[string]any) string {
	if schemas[name]["type"] == "object" && !strings.HasSuffix(name, "Request") {
		return name + "DTO"
	}
	return name
}

func ts(schema map[string]any, schemas map[string]map[string]any) string {
	if schema == nil {
		panic("missing edge schema")
	}
	for _, key := range []string{"oneOf", "allOf", "not"} {
		if _, found := schema[key]; found {
			panic("unsupported edge schema keyword: " + key)
		}
	}
	var result string
	if ref, ok := schema["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/components/schemas/")
		if schemas[name] == nil {
			panic("unknown schema reference: " + ref)
		}
		return typeName(name, schemas)
	}
	if values, ok := schema["enum"].([]any); ok {
		parts := make([]string, len(values))
		for i, value := range values {
			raw, err := json.Marshal(value)
			must(err)
			parts[i] = string(raw)
		}
		result = strings.Join(parts, " | ")
	} else {
		switch schema["type"] {
		case "string", "boolean":
			result = schema["type"].(string)
		case "integer", "number":
			result = "number"
		case "array":
			result = "Array<" + ts(schema["items"].(map[string]any), schemas) + ">"
		case "object", nil:
			// OpenAPI anyOf branches can refine an enclosing object without
			// repeating its type. A free-form schema ({}) stays unknown.
			properties, _ := schema["properties"].(map[string]any)
			if schema["type"] == nil && properties == nil {
				result = "unknown"
				break
			}
			required := map[string]bool{}
			if fields, ok := schema["required"].([]any); ok {
				for _, field := range fields {
					required[field.(string)] = true
				}
			}
			parts := make([]string, 0, len(properties))
			for _, key := range slices.Sorted(maps.Keys(properties)) {
				optional := "?"
				if required[key] {
					optional = ""
				}
				parts = append(parts, "  "+key+optional+": "+strings.ReplaceAll(ts(properties[key].(map[string]any), schemas), "\n", "\n  ")+";")
			}
			result = "{\n" + strings.Join(parts, "\n") + "\n}"
		default:
			panic(fmt.Sprintf("unsupported edge schema: %v", schema))
		}
	}
	if branches, ok := schema["anyOf"].([]any); ok {
		alternatives := make([]string, len(branches))
		for i, branch := range branches {
			alternatives[i] = ts(branch.(map[string]any), schemas)
		}
		union := strings.Join(alternatives, " | ")
		if result == "unknown" {
			result = union
		} else {
			result += " & (" + union + ")"
		}
	}
	if schema["nullable"] == true {
		result += " | null"
	}
	return result
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
