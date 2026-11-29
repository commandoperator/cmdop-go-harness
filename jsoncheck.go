package agent

import (
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxJSONDepth       = 64
	maxJSONTokens      = 8192
	maxJSONNumberBytes = 128
	maxJSONExponent    = 512
)

// boundedToolJSON applies resource and ambiguity policy before the standard
// decoder and the schema engine. It does not implement JSON Schema.
func boundedToolJSON(raw string) bool {
	if len(raw) > maxToolBytes || !utf8.ValidString(raw) {
		return false
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	budget := maxJSONTokens
	if !guardValue(d, 0, &budget) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

func guardToken(d *json.Decoder, budget *int) (json.Token, bool) {
	if *budget <= 0 {
		return nil, false
	}
	*budget = *budget - 1
	t, err := d.Token()
	return t, err == nil
}

func guardValue(d *json.Decoder, depth int, budget *int) bool {
	if depth > maxJSONDepth {
		return false
	}
	t, ok := guardToken(d, budget)
	if !ok {
		return false
	}
	switch t {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			key, ok := guardToken(d, budget)
			s, isString := key.(string)
			if !ok || !isString {
				return false
			}
			folded := foldJSONKey(s)
			if seen[folded] {
				return false
			}
			seen[folded] = true
			if !guardValue(d, depth+1, budget) {
				return false
			}
		}
		end, ok := guardToken(d, budget)
		return ok && end == json.Delim('}')
	case json.Delim('['):
		for d.More() {
			if !guardValue(d, depth+1, budget) {
				return false
			}
		}
		end, ok := guardToken(d, budget)
		return ok && end == json.Delim(']')
	default:
		if n, ok := t.(json.Number); ok {
			return boundedNumber(string(n))
		}
		_, delim := t.(json.Delim)
		return !delim
	}
}

// The default Go struct decoder can match fields case-insensitively. Reject
// colliding keys, including Unicode fold equivalents, rather than letting one
// raw input property silently overwrite another during typed decoding.
func foldJSONKey(s string) string {
	return strings.Map(func(r rune) rune {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, s)
}

// Cap decimal expansion before passing untrusted numbers to exact rational
// arithmetic. The limit covers ordinary numeric values and large identifiers.
func boundedNumber(s string) bool {
	if len(s) > maxJSONNumberBytes {
		return false
	}
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		exponent, err := strconv.Atoi(s[i+1:])
		return err == nil && exponent >= -maxJSONExponent && exponent <= maxJSONExponent
	}
	return true
}
