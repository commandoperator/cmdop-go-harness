package gemini

import (
	"encoding/json"
	agent "github.com/commandoperator/cmdop-go-harness"
	"google.golang.org/genai"
	"strings"
)

type request struct {
	Contents []json.RawMessage       `json:"contents"`
	System   *genai.Content          `json:"systemInstruction,omitempty"`
	Tools    []*genai.Tool           `json:"tools,omitempty"`
	Config   *genai.GenerationConfig `json:"generationConfig"`
}

type rawContent struct {
	Role  string            `json:"role"`
	Parts []json.RawMessage `json:"parts"`
}

func (c *Client) request(req agent.ModelRequest) (request, error) {
	w := request{Config: &genai.GenerationConfig{CandidateCount: 1, MaxOutputTokens: c.maxTokens}}
	appendContent := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return ErrProtocol
		}
		w.Contents = append(w.Contents, b)
		return nil
	}
	needUser := true
	var pending []invocation
	var outputs []*genai.Part
	ids := map[string]bool{}
	nativeBytes := 0
	for i, m := range req.Messages {
		if m.Native != nil && m.Role != agent.RoleAssistant {
			return request{}, ErrProtocol
		}
		if len(pending) > 0 && m.Role != agent.RoleTool {
			return request{}, ErrProtocol
		}
		switch m.Role {
		case agent.RoleSystem:
			if i != 0 || m.ToolError || m.ToolCallID != "" || len(m.ToolCalls) > 0 {
				return request{}, ErrProtocol
			}
			w.System = &genai.Content{Parts: []*genai.Part{{Text: m.Text}}}
		case agent.RoleUser:
			if !needUser || strings.TrimSpace(m.Text) == "" || m.ToolError || m.ToolCallID != "" || len(m.ToolCalls) > 0 {
				return request{}, ErrProtocol
			}
			if err := appendContent(&genai.Content{Role: "user", Parts: []*genai.Part{{Text: m.Text}}}); err != nil {
				return request{}, err
			}
			needUser = false
		case agent.RoleAssistant:
			if needUser || m.ToolError || m.ToolCallID != "" || (strings.TrimSpace(m.Text) == "" && len(m.ToolCalls) == 0) {
				return request{}, ErrProtocol
			}
			if m.Native == nil {
				return request{}, ErrUnsupported
			}
			if len(m.Native.Data) > maxHistoryBytes-nativeBytes {
				return request{}, ErrLimit
			}
			nativeBytes += len(m.Native.Data)
			content, calls, err := c.replay(m)
			if err != nil {
				return request{}, err
			}
			for _, call := range calls {
				if ids[call.call.ID] {
					return request{}, ErrProtocol
				}
				ids[call.call.ID] = true
			}
			if err := appendContent(content); err != nil {
				return request{}, err
			}
			pending = calls
			needUser = len(pending) == 0
		case agent.RoleTool:
			if len(pending) == 0 || m.ToolCallID != pending[0].call.ID || len(m.ToolCalls) > 0 {
				return request{}, ErrProtocol
			}
			call := pending[0]
			key := "output"
			if m.ToolError {
				key = "error"
			}
			outputs = append(outputs, &genai.Part{FunctionResponse: &genai.FunctionResponse{ID: call.providerID, Name: call.call.Name, Response: map[string]any{key: m.Text}}})
			pending = pending[1:]
			if len(pending) == 0 {
				if err := appendContent(&genai.Content{Role: "user", Parts: outputs}); err != nil {
					return request{}, err
				}
				outputs = nil
			}
			needUser = false
		default:
			return request{}, ErrProtocol
		}
	}
	if len(w.Contents) == 0 || len(pending) > 0 || needUser {
		return request{}, ErrProtocol
	}
	if len(req.Tools) > 0 {
		tool := &genai.Tool{}
		for _, t := range req.Tools {
			if !functionName.MatchString(t.Name) || !object(t.InputSchema) {
				return request{}, ErrProtocol
			}
			tool.FunctionDeclarations = append(tool.FunctionDeclarations, &genai.FunctionDeclaration{Name: t.Name, Description: t.Description, ParametersJsonSchema: t.InputSchema})
		}
		w.Tools = []*genai.Tool{tool}
	}
	return w, nil
}
