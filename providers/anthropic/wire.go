package anthropic

import (
	"encoding/json"
	"strings"

	agent "github.com/commandoperator/cmdop-go-harness"
)

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   *string         `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}
type message struct {
	Role    string  `json:"role"`
	Content []block `json:"content"`
}
type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}
type request struct {
	Model     string    `json:"model"`
	MaxTokens int       `json:"max_tokens"`
	Stream    bool      `json:"stream"`
	System    string    `json:"system,omitempty"`
	Messages  []message `json:"messages"`
	Tools     []tool    `json:"tools,omitempty"`
}

func object(raw string) bool {
	raw = strings.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{' && json.Valid([]byte(raw))
}

// The common history stores individual tool results. Messages requires all
// results for an assistant turn in one immediately following user message.
func makeRequest(model string, maxTokens int, req agent.ModelRequest) (request, error) {
	w := request{Model: model, MaxTokens: maxTokens, Stream: true}
	for _, t := range req.Tools {
		if !object(string(t.InputSchema)) {
			return request{}, ErrProtocol
		}
		w.Tools = append(w.Tools, tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
	}
	needUser := true
	var pending []agent.ToolCall
	for i, m := range req.Messages {
		if m.Native != nil {
			return request{}, ErrUnsupported
		}
		if len(pending) > 0 && m.Role != agent.RoleTool {
			return request{}, ErrProtocol
		}
		switch m.Role {
		case agent.RoleSystem:
			if i != 0 || len(m.ToolCalls) != 0 || m.ToolCallID != "" || m.ToolError {
				return request{}, ErrProtocol
			}
			w.System = m.Text
		case agent.RoleUser:
			if !needUser || strings.TrimSpace(m.Text) == "" || len(m.ToolCalls) != 0 || m.ToolCallID != "" || m.ToolError {
				return request{}, ErrProtocol
			}
			w.Messages = append(w.Messages, message{Role: "user", Content: []block{{Type: "text", Text: m.Text}}})
			needUser = false
		case agent.RoleAssistant:
			if needUser || m.ToolCallID != "" || m.ToolError {
				return request{}, ErrProtocol
			}
			b := []block{}
			if m.Text != "" {
				b = append(b, block{Type: "text", Text: m.Text})
			}
			ids := map[string]bool{}
			for _, tc := range m.ToolCalls {
				if tc.ID == "" || tc.Name == "" || ids[tc.ID] || !object(tc.Arguments) {
					return request{}, ErrProtocol
				}
				ids[tc.ID] = true
				b = append(b, block{Type: "tool_use", ID: tc.ID, Name: tc.Name, Input: json.RawMessage(tc.Arguments)})
			}
			if len(b) == 0 {
				return request{}, ErrProtocol
			}
			w.Messages = append(w.Messages, message{Role: "assistant", Content: b})
			pending = append([]agent.ToolCall(nil), m.ToolCalls...)
			needUser = len(pending) == 0
		case agent.RoleTool:
			if len(pending) == 0 || m.ToolCallID != pending[0].ID || len(m.ToolCalls) != 0 {
				return request{}, ErrProtocol
			}
			if w.Messages[len(w.Messages)-1].Role == "assistant" {
				w.Messages = append(w.Messages, message{Role: "user"})
			}
			last := &w.Messages[len(w.Messages)-1]
			content := m.Text
			last.Content = append(last.Content, block{Type: "tool_result", ToolUseID: m.ToolCallID, Content: &content, IsError: m.ToolError})
			pending = pending[1:]
			needUser = false
		default:
			return request{}, ErrProtocol
		}
	}
	if len(w.Messages) == 0 || len(pending) > 0 || w.Messages[len(w.Messages)-1].Role != "user" {
		return request{}, ErrProtocol
	}
	return w, nil
}

type usage struct {
	Input       *int64 `json:"input_tokens"`
	Output      *int64 `json:"output_tokens"`
	CacheRead   *int64 `json:"cache_read_input_tokens"`
	CacheCreate *int64 `json:"cache_creation_input_tokens"`
}
type delta struct {
	Type       string `json:"type"`
	Text       string `json:"text"`
	Partial    string `json:"partial_json"`
	StopReason string `json:"stop_reason"`
}
type initialMessage struct {
	Role       string  `json:"role"`
	Content    []block `json:"content"`
	StopReason string  `json:"stop_reason"`
	Usage      *usage  `json:"usage"`
}
type event struct {
	Type    string          `json:"type"`
	Index   *int            `json:"index"`
	Message *initialMessage `json:"message"`
	Block   *block          `json:"content_block"`
	Delta   *delta          `json:"delta"`
	Usage   *usage          `json:"usage"`
}
