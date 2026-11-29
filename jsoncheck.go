package agent

import (
	"encoding/json"
	"strings"
)

// uniqueJSON rejects ambiguous repeated object members, including nested
// objects, and bounds nesting before the typed decoder sees the input.
func uniqueJSON(raw string) bool {
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	return uniqueValue(d, 0)
}

func uniqueValue(d *json.Decoder, depth int) bool {
	if depth > 64 {
		return false
	}
	t, err := d.Token()
	if err != nil {
		return false
	}
	switch t {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			s, ok := key.(string)
			if err != nil || !ok || seen[s] {
				return false
			}
			seen[s] = true
			if !uniqueValue(d, depth+1) {
				return false
			}
		}
		t, err := d.Token()
		return err == nil && t == json.Delim('}')
	case json.Delim('['):
		for d.More() {
			if !uniqueValue(d, depth+1) {
				return false
			}
		}
		t, err := d.Token()
		return err == nil && t == json.Delim(']')
	default:
		_, delim := t.(json.Delim)
		return !delim
	}
}
