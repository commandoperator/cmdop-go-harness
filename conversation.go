package agent

import (
	"encoding/json"
	"strings"

	"github.com/commandoperator/cmdop-go-harness/internal/nativepayload"
)

const (
	maxNativeBytes        = nativepayload.MaxBytes
	maxNativeHistoryBytes = nativepayload.MaxHistoryBytes
)

// Role describes a message's position in a conversation.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message contains text, an assistant's tool calls, or a tool's response.
type Message struct {
	Role       Role
	Text       string
	ToolCalls  []ToolCall
	ToolCallID string
	ToolError  bool
	Native     *NativeHistory // Assistant-only, for the declaring model format.
}

// NativeHistory carries adapter-owned assistant data for the same provider
// context only. Treat Data as sensitive. It is not tool authority, a portable
// session, or a cryptographic integrity guarantee.
type NativeHistory struct {
	Format string
	Data   json.RawMessage
}

func nativeSize(n *NativeHistory, format string) (int, bool) {
	if n == nil {
		return 0, true
	}
	return nativepayload.Size(n.Format, format, n.Data)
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

func validateCalls(calls []ToolCall, ids map[string]bool) error {
	for _, call := range calls {
		if strings.TrimSpace(call.ID) == "" || !toolNamePattern.MatchString(call.Name) || ids[call.ID] {
			return ErrInvalidResponse
		}
		ids[call.ID] = true
	}
	return nil
}

// ValidateHistory validates complete prior turns and the shape of optional
// native assistant data for the declared model format. Empty format rejects
// native attachments. It does not establish successful execution, validate
// provider-specific payloads or authorize effects.
func ValidateHistory(messages []Message, nativeFormat string) error {
	if nativeFormat != "" && !nativepayload.ValidFormat(nativeFormat) {
		return ErrInvalidHistory
	}
	if _, err := historyIDs(messages); err != nil {
		return err
	}
	_, err := historyNativeBytes(messages, nativeFormat)
	return err
}

// historyIDs accepts only complete prior turns, including paired tool results.
// Incomplete or ambiguous histories must be reconciled explicitly by a caller.
func historyIDs(messages []Message) (map[string]bool, error) {
	ids := make(map[string]bool)
	want := RoleUser
	var pending []ToolCall
	for i, msg := range messages {
		if i == 0 && msg.Role == RoleSystem {
			if len(msg.ToolCalls) != 0 || msg.ToolCallID != "" || msg.ToolError {
				return nil, ErrInvalidHistory
			}
			continue
		}
		if msg.Role != want {
			return nil, ErrInvalidHistory
		}
		switch msg.Role {
		case RoleUser:
			if len(msg.ToolCalls) != 0 || msg.ToolCallID != "" || msg.ToolError || strings.TrimSpace(msg.Text) == "" {
				return nil, ErrInvalidHistory
			}
			want = RoleAssistant
		case RoleAssistant:
			if msg.ToolCallID != "" || msg.ToolError || validateCalls(msg.ToolCalls, ids) != nil {
				return nil, ErrInvalidHistory
			}
			pending = msg.ToolCalls
			if len(pending) == 0 {
				if strings.TrimSpace(msg.Text) == "" {
					return nil, ErrInvalidHistory
				}
				want = RoleUser
			} else {
				want = RoleTool
			}
		case RoleTool:
			if len(msg.ToolCalls) != 0 || len(pending) == 0 || msg.ToolCallID != pending[0].ID {
				return nil, ErrInvalidHistory
			}
			pending = pending[1:]
			if len(pending) == 0 {
				want = RoleAssistant
			}
		}
	}
	if want != RoleUser {
		return nil, ErrInvalidHistory
	}
	return ids, nil
}
