package transport

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Decode once, before map assignment can erase duplicate authority fields.
// Keep numeric tokens exact and match encoding/json's case-insensitive struct
// folding, including escaped keys and non-ASCII simple-fold equivalents.
func decodeResponsesObject(raw []byte) (map[string]any, error) {
	if !utf8.Valid(raw) || !validResponsesSurrogates(raw) {
		return nil, errInvalidResponsesEnvelope
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	v, err := readResponsesValue(d, 0)
	object, ok := v.(map[string]any)
	if err != nil || !ok {
		return nil, errInvalidResponsesEnvelope
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errInvalidResponsesEnvelope
	}
	return object, nil
}

func readResponsesValue(d *json.Decoder, depth int) (any, error) {
	if depth >= 256 {
		return nil, errInvalidResponsesEnvelope
	}
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	var v any
	switch t {
	case json.Delim('{'):
		obj := make(map[string]any)
		seen := make(map[string]bool)
		for d.More() {
			token, err := d.Token()
			key, ok := token.(string)
			if err != nil || !ok {
				return nil, errInvalidResponsesEnvelope
			}
			folded := strings.Map(func(r rune) rune {
				minimum := r
				for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
					minimum = min(minimum, next)
				}
				return minimum
			}, key)
			if seen[folded] {
				return nil, errInvalidResponsesEnvelope
			}
			seen[folded] = true
			obj[key], err = readResponsesValue(d, depth+1)
			if err != nil {
				return nil, err
			}
		}
		v = obj
	case json.Delim('['):
		arr := make([]any, 0)
		for d.More() {
			item, err := readResponsesValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, item)
		}
		v = arr
	default:
		return t, nil
	}
	_, err = d.Token() // Decoder checks the corresponding closing delimiter.
	return v, err
}

// encoding/json otherwise substitutes U+FFFD for unpaired UTF-16 escapes.
func validResponsesSurrogates(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if i+4 >= len(raw) || raw[i] != 'u' {
			continue
		}
		code, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		i += 4
		if code < 0xd800 || code > 0xdfff {
			continue
		}
		if code >= 0xdc00 || i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
			return false
		}
		low, _ := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}
