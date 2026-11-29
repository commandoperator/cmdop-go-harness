package agent

import (
	"strings"
)

func validateCalls(calls []ToolCall, ids map[string]bool) error {
	for _, call := range calls {
		if strings.TrimSpace(call.ID) == "" || !toolNamePattern.MatchString(call.Name) || ids[call.ID] {
			return ErrInvalidResponse
		}
		ids[call.ID] = true
	}
	return nil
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
