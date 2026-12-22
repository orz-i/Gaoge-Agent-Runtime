package main

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type contractPaths map[string]map[string]struct {
	ID string `yaml:"operationId"`
}

var identifier = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_]*$")

// Each path parameter occupies one segment. Fail generation instead of silently
// omitting a new, unsupported operation or emitting an ambiguous route.
func operationBuilders(paths contractPaths) (string, error) {
	if len(paths) == 0 {
		return "", fmt.Errorf("OpenAPI has no paths")
	}
	var out strings.Builder
	out.WriteString("// Code generated from contracts/agent-runtime/v1/openapi.yaml; DO NOT EDIT.\n")
	out.WriteString("export type RuntimeOperation = { readonly method: string; readonly path: string };\n")
	out.WriteString("export const operations = {\n")
	seen := map[string]bool{}
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		parts := strings.Split(path, "/")
		if parts[0] != "" || len(parts) < 2 {
			return "", fmt.Errorf("invalid OpenAPI path %q", path)
		}
		var args, expression []string
		var literal strings.Builder
		used := map[string]bool{}
		for _, part := range parts[1:] {
			if part == "" {
				return "", fmt.Errorf("empty path segment in %q", path)
			}
			literal.WriteByte('/')
			if !strings.ContainsAny(part, "{}") {
				literal.WriteString(part)
				continue
			}
			param, ok := strings.CutPrefix(part, "{")
			param, end := strings.CutSuffix(param, "}")
			if !ok || !end || !identifier.MatchString(param) || used[param] {
				return "", fmt.Errorf("invalid path parameter in %q", path)
			}
			used[param] = true
			args = append(args, param+": string")
			expression = append(expression, strconv.Quote(literal.String()), "encodeURIComponent("+param+")")
			literal.Reset()
		}
		if literal.Len() > 0 {
			expression = append(expression, strconv.Quote(literal.String()))
		}
		if len(paths[path]) == 0 {
			return "", fmt.Errorf("no HTTP methods for %q", path)
		}

		for _, method := range slices.Sorted(maps.Keys(paths[path])) {
			if method != "get" && method != "post" {
				return "", fmt.Errorf("unsupported HTTP operation %s %s", method, path)
			}
			id := paths[path][method].ID
			if !identifier.MatchString(id) || seen[id] {
				return "", fmt.Errorf("missing, invalid or duplicate operationId %q at %s %s", id, method, path)
			}
			seen[id] = true
			fmt.Fprintf(&out, "  %s: (%s): RuntimeOperation => ({ method: %q, path: %s }),\n", id, strings.Join(args, ", "), strings.ToUpper(method), strings.Join(expression, " + "))
		}
	}
	out.WriteString("};\n")
	return out.String(), nil
}
