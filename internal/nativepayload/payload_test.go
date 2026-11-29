package nativepayload

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFormatAndSize(t *testing.T) {
	for _, format := range []string{"", " fixture", "fixture\n", strings.Repeat("x", 129), string([]byte{0xff})} {
		if ValidFormat(format) {
			t.Errorf("invalid format accepted")
		}
	}
	if !ValidFormat("fixture.native") {
		t.Fatal("valid format refused")
	}
	for _, tc := range []struct {
		actual, expected, data string
		valid                  bool
	}{
		{"fixture", "fixture", "{}", true},
		{"fixture", "fixture", " { \"n\": 1 } ", true},
		{"other", "fixture", "{}", false},
		{"fixture", "", "{}", false},
		{"fixture", "fixture", "null", false},
		{"fixture", "fixture", "[]", false},
		{"fixture", "fixture", "{", false},
		{"fixture", "fixture", "{\"n\":\"" + string([]byte{0xff}) + "\"}", false},
		{"fixture", "fixture", "{\"n\":\"" + strings.Repeat("x", MaxBytes) + "\"}", false},
	} {
		n, ok := Size(tc.actual, tc.expected, json.RawMessage(tc.data))
		if ok != tc.valid || ok && n != len(tc.data) || !ok && n != 0 {
			t.Errorf("unexpected payload validation: %d %v", n, ok)
		}
	}
}
