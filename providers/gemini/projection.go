package gemini

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	agent "github.com/commandoperator/cmdop-go-harness"
	"google.golang.org/genai"
	"strings"
)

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
