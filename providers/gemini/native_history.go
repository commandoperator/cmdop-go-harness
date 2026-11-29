package gemini

import (
	"encoding/json"
	agent "github.com/commandoperator/cmdop-go-harness"
)

type nativePayload struct {
	Context nativeContext     `json:"context"`
	Parts   []json.RawMessage `json:"parts"`
	CallIDs []string          `json:"call_ids"`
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
