package harness

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
)

const maxAuthorityJSONDepth = 512

// decodeUniqueAuthorityJSON rejects duplicate keys at every nesting level,
// including keys which differ only in their JSON escaping. json.Unmarshal
// does NOT reject such keys. UseNumber also preserves exact numeric tokens
// when comparing an original Resolved Interaction to its immutable Item.
func decodeUniqueAuthorityJSON(raw json.RawMessage) (any, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	parsed, ok := parseUniqueAuthorityJSON(decoder, 0)
	_, err := decoder.Token()
	return parsed, ok && err == io.EOF
}

func parseUniqueAuthorityJSON(decoder *json.Decoder, depth int) (any, bool) {
	token, err := decoder.Token()
	if err != nil || depth >= maxAuthorityJSONDepth {
		return nil, false
	}
	delim, compound := token.(json.Delim)
	if !compound {
		return token, true
	}
	var fields map[string]any
	var values []any
	if delim == '{' {
		fields = make(map[string]any)
	}
	for decoder.More() {
		var key string
		if fields != nil {
			name, err := decoder.Token()
			var ok bool
			key, ok = name.(string)
			if _, duplicate := fields[key]; err != nil || !ok || duplicate {
				return nil, false
			}
		}
		value, ok := parseUniqueAuthorityJSON(decoder, depth+1)
		if !ok {
			return nil, false
		}
		if fields != nil {
			fields[key] = value
		} else {
			values = append(values, value)
		}
	}
	closing, err := decoder.Token()
	if fields != nil {
		return fields, err == nil && closing == json.Delim('}')
	}
	return values, delim == '[' && err == nil && closing == json.Delim(']')
}

// decodeTypedAuthorityJSON accepts exactly one unambiguous first-party
// typed proof: duplicate JSON keys (including nested keys), unknown fields,
// case-aliases and non-canonical values cannot change the decoded authority.
//
// The decoded struct must round-trip to the same JSON value with canonical
// field names. This rejects e.g. "Status" and "status" as separate keys
// that encoding/json would otherwise map onto the same Go struct field.
func decodeTypedAuthorityJSON(raw json.RawMessage, value any) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return false
	}
	canonical, err := json.Marshal(value)
	return err == nil && sameUniqueAuthorityJSON(raw, canonical)
}

func sameUniqueAuthorityJSON(left, right json.RawMessage) bool {
	l, lOK := decodeUniqueAuthorityJSON(left)
	r, rOK := decodeUniqueAuthorityJSON(right)
	return lOK && rOK && reflect.DeepEqual(l, r)
}
