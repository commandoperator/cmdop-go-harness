// Package nativepayload validates the shape and size of opaque model metadata.
// It does not interpret provider-specific data.
package nativepayload

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxBytes        = 1 << 20
	MaxHistoryBytes = 8 << 20
)

// ValidFormat checks the format identifier.
func ValidFormat(s string) bool {
	return len(s) > 0 && len(s) <= 128 && utf8.ValidString(s) && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Size validates one non-nil opaque payload against the expected format.
func Size(actual, format string, data json.RawMessage) (int, bool) {
	if !ValidFormat(format) || actual != format || len(data) == 0 || len(data) > MaxBytes {
		return 0, false
	}
	raw := strings.TrimSpace(string(data))
	if len(raw) == 0 || raw[0] != '{' || !json.Valid(data) || !utf8.Valid(data) {
		return 0, false
	}
	return len(data), true
}
