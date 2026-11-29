package agent

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxNativeBytes        = 1 << 20
	maxNativeHistoryBytes = 8 << 20
)

// NativeHistory carries adapter-owned assistant data for the same provider
// context only. Treat Data as sensitive. It is not tool authority, a portable
// session, or a cryptographic integrity guarantee.
type NativeHistory struct {
	Format string
	Data   json.RawMessage
}

// NativeHistoryModel is an optional Model capability. A nonempty format
// opts into retaining and accepting assistant metadata of exactly that format.
// The model must validate the provider context and payload before network use.
type NativeHistoryModel interface {
	NativeHistoryFormat() string
}

func validNativeFormat(s string) bool {
	return len(s) > 0 && len(s) <= 128 && utf8.ValidString(s) && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func nativeSize(n *NativeHistory, format string) (int, bool) {
	if n == nil {
		return 0, true
	}
	if !validNativeFormat(format) || n.Format != format || len(n.Data) == 0 || len(n.Data) > maxNativeBytes {
		return 0, false
	}
	raw := strings.TrimSpace(string(n.Data))
	if len(raw) == 0 || raw[0] != '{' || !json.Valid(n.Data) || !utf8.Valid(n.Data) {
		return 0, false
	}
	return len(n.Data), true
}

func historyNativeBytes(messages []Message, format string) (int, error) {
	total := 0
	for _, m := range messages {
		if m.Native != nil && m.Role != RoleAssistant {
			return 0, ErrInvalidHistory
		}
		n, ok := nativeSize(m.Native, format)
		if !ok || n > maxNativeHistoryBytes-total {
			return 0, ErrInvalidHistory
		}
		total += n
	}
	return total, nil
}

func cloneNative(n *NativeHistory) *NativeHistory {
	if n == nil {
		return nil
	}
	return &NativeHistory{Format: n.Format, Data: append(json.RawMessage(nil), n.Data...)}
}
