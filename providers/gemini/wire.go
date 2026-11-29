package gemini

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"

	agent "github.com/commandoperator/cmdop-go-agent"
	"google.golang.org/genai"
)

type nativePayload struct {
	Context nativeContext     `json:"context"`
	Parts   []json.RawMessage `json:"parts"`
	CallIDs []string          `json:"call_ids"`
}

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

type invocation struct {
	call       agent.ToolCall
	providerID string
}
type projection struct {
	text      strings.Builder
	calls     []invocation
	ids       map[string]bool
	remoteIDs map[string]bool
}

func object(raw []byte) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && t[0] == '{' && json.Valid(t)
}

func keys(raw []byte, allowed ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if !object(raw) || json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, ErrProtocol
	}
	for k := range fields {
		found := false
		for _, a := range allowed {
			if a == k {
				found = true
				break
			}
		}
		if !found {
			return nil, ErrUnsupported
		}
	}
	return fields, nil
}

// parsePart uses SDK types without the lossy high-level map conversion.
// Preserve original JSON for replay and exact arguments for tool validation.
func parsePart(raw json.RawMessage) (*genai.Part, string, error) {
	fields, err := keys(raw, "text", "functionCall", "thoughtSignature", "thought")
	if err != nil {
		return nil, "", err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var p genai.Part
	if d.Decode(&p) != nil {
		return nil, "", ErrProtocol
	}
	if p.Thought {
		return nil, "", ErrUnsupported
	}
	if _, ok := fields["thoughtSignature"]; ok && len(p.ThoughtSignature) == 0 {
		return nil, "", ErrProtocol
	}
	if _, ok := fields["text"]; ok && p.FunctionCall != nil {
		return nil, "", ErrUnsupported
	}
	args := ""
	if p.FunctionCall != nil {
		f, err := keys(fields["functionCall"], "id", "name", "args")
		if err != nil {
			return nil, "", err
		}
		if !functionName.MatchString(p.FunctionCall.Name) || len(p.FunctionCall.ID) > 256 || strings.TrimSpace(p.FunctionCall.ID) != p.FunctionCall.ID {
			return nil, "", ErrProtocol
		}
		a, exists := f["args"]
		if !exists {
			a = json.RawMessage("{}")
		}
		if len(a) > maxArguments {
			return nil, "", ErrLimit
		}
		if !object(a) {
			return nil, "", ErrProtocol
		}
		var buf bytes.Buffer
		if json.Compact(&buf, a) != nil {
			return nil, "", ErrProtocol
		}
		args = buf.String()
	} else {
		if _, ok := fields["functionCall"]; ok {
			return nil, "", ErrProtocol
		}
		if p.Text == "" && len(p.ThoughtSignature) == 0 {
			return nil, "", ErrProtocol
		}
	}
	return &p, args, nil
}

func localID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", ErrTransport
	}
	return "gemini-" + hex.EncodeToString(b[:]), nil
}

func (p *projection) add(raw json.RawMessage, knownID string, replay, allowUnsigned bool) (string, error) {
	part, args, err := parsePart(raw)
	if err != nil {
		return "", err
	}
	if part.FunctionCall == nil {
		if len(p.calls) > 0 && part.Text != "" {
			return "", ErrUnsupported
		}
		if len(part.Text) > maxNativeBytes-p.text.Len() {
			return "", ErrLimit
		}
		p.text.WriteString(part.Text)
		return part.Text, nil
	}
	f := part.FunctionCall
	if len(p.calls) >= maxCalls {
		return "", ErrLimit
	}
	if len(p.calls) == 0 && !allowUnsigned && len(part.ThoughtSignature) == 0 {
		return "", ErrUnsupported
	}
	id := knownID
	if replay {
		if id == "" || len(id) > 256 || strings.TrimSpace(id) != id || (f.ID != "" && id != f.ID) {
			return "", ErrProtocol
		}
	} else {
		id = f.ID
		if id == "" {
			id, err = localID()
			if err != nil {
				return "", err
			}
		}
	}
	if p.ids[id] || (f.ID != "" && p.remoteIDs[f.ID]) {
		return "", ErrProtocol
	}
	p.ids[id] = true
	if f.ID != "" {
		p.remoteIDs[f.ID] = true
	}
	p.calls = append(p.calls, invocation{call: agent.ToolCall{ID: id, Name: f.Name, Arguments: args}, providerID: f.ID})
	return "", nil
}

func newProjection() *projection {
	return &projection{ids: map[string]bool{}, remoteIDs: map[string]bool{}}
}

func (c *Client) replay(m agent.Message) (rawContent, []invocation, error) {
	n := m.Native
	if n == nil || n.Format != nativeFormat {
		return rawContent{}, nil, ErrUnsupported
	}
	if len(n.Data) > maxNativeBytes {
		return rawContent{}, nil, ErrLimit
	}
	var data nativePayload
	if json.Unmarshal(n.Data, &data) != nil || data.Context != c.context || len(data.Parts) == 0 || len(data.Parts) > maxParts {
		return rawContent{}, nil, ErrProtocol
	}
	p := newProjection()
	for _, raw := range data.Parts {
		id := ""
		if len(p.calls) < len(data.CallIDs) {
			id = data.CallIDs[len(p.calls)]
		}
		if _, err := p.add(raw, id, true, c.allowUnsigned); err != nil {
			return rawContent{}, nil, err
		}
	}
	if p.text.String() != m.Text || len(p.calls) != len(m.ToolCalls) || len(p.calls) != len(data.CallIDs) {
		return rawContent{}, nil, ErrProtocol
	}
	for i, call := range p.calls {
		if call.call != m.ToolCalls[i] {
			return rawContent{}, nil, ErrProtocol
		}
	}
	return rawContent{Role: "model", Parts: data.Parts}, p.calls, nil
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
