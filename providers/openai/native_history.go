package openai

import (
	"encoding/json"
	"reflect"
	"strings"

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
)

const responsesNativeFormat = "openai.responses.items.v1"

// Scope is a non-secret caller label identifying the trusted provider account
// and conversation context. Equality is an integration check, not an ACL.
type nativeContext struct {
	Scope    string `json:"scope"`
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
}
type nativePayload struct {
	Context nativeContext     `json:"context"`
	Items   []json.RawMessage `json:"items"`
}

func (c *ResponsesClient) NativeHistoryFormat() string {
	if c.native == nil {
		return ""
	}
	return responsesNativeFormat
}

func makeNative(ctx *nativeContext, output []responseItem) (*agent.NativeHistory, error) {
	if ctx == nil {
		return nil, nil
	}
	p := nativePayload{Context: *ctx}
	for _, it := range output {
		p.Items = append(p.Items, it.raw)
	}
	data, err := json.Marshal(p)
	if err != nil {
		return nil, ErrProtocol
	}
	if len(data) > maxEventBytes {
		return nil, ErrLimit
	}
	return &agent.NativeHistory{Format: responsesNativeFormat, Data: data}, nil
}

func sameJSON(a, b json.RawMessage) bool {
	decode := func(raw json.RawMessage) (any, error) {
		var v any
		d := json.NewDecoder(strings.NewReader(string(raw)))
		d.UseNumber()
		err := d.Decode(&v)
		return v, err
	}
	x, e := decode(a)
	y, f := decode(b)
	return e == nil && f == nil && reflect.DeepEqual(x, y)
}

func validReasoningFinal(it responseItem) bool {
	return (it.Status == "" || it.Status == "completed") &&
		strings.TrimSpace(it.EncryptedContent) != "" && it.Summary != nil && len(it.Summary) == 0 && len(it.Content) == 0
}

// replayNative validates completed output projections before the SDK receives
// the original items. Data is trusted caller-owned history, not permission to
// run a function. No other provider/model/context is accepted.
func (c *ResponsesClient) replayNative(m agent.Message) ([]responses.ResponseInputItemUnionParam, error) {
	if c.native == nil || m.Native == nil || m.Native.Format != responsesNativeFormat {
		return nil, ErrUnsupported
	}
	if len(m.Native.Data) > maxEventBytes {
		return nil, ErrLimit
	}
	var p nativePayload
	if json.Unmarshal(m.Native.Data, &p) != nil || p.Context != *c.native || len(p.Items) == 0 || len(p.Items) > maxResponseItems {
		return nil, ErrProtocol
	}
	var text strings.Builder
	var calls []agent.ToolCall
	items := make([]responses.ResponseInputItemUnionParam, 0, len(p.Items))
	ids := map[string]bool{}
	callIDs := map[string]bool{}
	seenTool := false
	for _, raw := range p.Items {
		var it responseItem
		if json.Unmarshal(raw, &it) != nil || it.ID == "" || len(it.ID) > 256 || ids[it.ID] {
			return nil, ErrProtocol
		}
		ids[it.ID] = true
		if err := supportedItem(it, true); err != nil {
			return nil, err
		}
		switch it.Type {
		case "reasoning":
			if !validReasoningFinal(it) {
				return nil, ErrProtocol
			}
		case "message":
			if seenTool || it.Status != "completed" || len(it.Content) == 0 || len(it.Content) > maxResponseParts {
				return nil, ErrProtocol
			}
			for _, part := range it.Content {
				if part.Type != "output_text" || len(part.Annotations) != 0 {
					return nil, ErrUnsupported
				}
				if len(part.Text) > maxTextBytes-text.Len() {
					return nil, ErrLimit
				}
				text.WriteString(part.Text)
			}
		case "function_call":
			if it.Status != "completed" || strings.TrimSpace(it.CallID) == "" || len(it.CallID) > 256 || strings.TrimSpace(it.Name) == "" || len(it.Name) > 64 ||
				it.Arguments == nil || len(*it.Arguments) > maxArguments || !responseObject(*it.Arguments) || callIDs[it.CallID] {
				return nil, ErrProtocol
			}
			if len(calls) >= maxCalls {
				return nil, ErrLimit
			}
			seenTool = true
			callIDs[it.CallID] = true
			calls = append(calls, agent.ToolCall{ID: it.CallID, Name: it.Name, Arguments: *it.Arguments})
		}
		items = append(items, param.Override[responses.ResponseInputItemUnionParam](raw))
	}
	if text.String() != m.Text || len(calls) != len(m.ToolCalls) {
		return nil, ErrProtocol
	}
	for i, call := range calls {
		if call != m.ToolCalls[i] {
			return nil, ErrProtocol
		}
	}
	return items, nil
}
