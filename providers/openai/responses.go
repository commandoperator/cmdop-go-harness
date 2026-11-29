package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	agent "github.com/commandoperator/cmdop-go-harness"
	sdk "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/responses"
)

// ResponsesConfig selects the stateless Responses subset.
// MaxOutputTokens must be positive. Only caller-registered functions are sent.
type ResponsesConfig struct {
	BaseURL         string
	Model           string
	APIKey          string
	MaxOutputTokens int64
	HTTPClient      *http.Client
	// NativeHistoryScope opts into native output items for one trusted provider
	// account/context. Use a non-secret label; never reuse it across accounts.
	NativeHistoryScope string
}

// ResponsesClient implements Model for the Responses API without server-side
// conversation IDs. Native history is an explicit same-context opt-in.
type ResponsesClient struct {
	transport       *Client
	maxOutputTokens int64
	native          *nativeContext
}

var _ agent.Model = (*ResponsesClient)(nil)

func NewResponses(cfg ResponsesConfig) (*ResponsesClient, error) {
	if cfg.MaxOutputTokens <= 0 {
		return nil, ErrProtocol
	}
	c, err := New(Config{BaseURL: cfg.BaseURL, Model: cfg.Model, APIKey: cfg.APIKey, HTTPClient: cfg.HTTPClient})
	if err != nil {
		return nil, err
	}
	client := &ResponsesClient{transport: c, maxOutputTokens: cfg.MaxOutputTokens}
	if scope := cfg.NativeHistoryScope; scope != "" {
		if len(scope) > 128 || strings.TrimSpace(scope) != scope || !utf8.ValidString(scope) || strings.IndexFunc(scope, unicode.IsControl) >= 0 {
			return nil, ErrProtocol
		}
		client.native = &nativeContext{Scope: scope, Endpoint: strings.TrimRight(cfg.BaseURL, "/"), Model: cfg.Model}
	}
	return client, nil
}

func (c *ResponsesClient) Complete(ctx context.Context, req agent.ModelRequest, emit func(string) error) (agent.ModelResponse, error) {
	if err := ctx.Err(); err != nil {
		return agent.ModelResponse{}, err
	}
	params, err := c.params(req)
	if err != nil {
		return agent.ModelResponse{}, err
	}
	// The official SDK supplies typed input and tool representations; raw
	// streaming keeps terminal validation and shared I/O policy explicit.
	body, err := json.Marshal(params)
	if err != nil {
		return agent.ModelResponse{}, ErrProtocol
	}
	// The streaming method normally adds stream=true; the raw transport does
	// not. Merge it into the SDK-produced request without changing schema numbers.
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil || envelope == nil {
		return agent.ModelResponse{}, ErrProtocol
	}
	envelope["stream"] = json.RawMessage("true")
	// The SDK's generic map serializer can normalize exact JSON numbers.
	// Preserve the caller-owned schema at the final encoding boundary, while
	// retaining the SDK's typed function metadata and input item construction.
	if len(req.Tools) != 0 {
		var tools []map[string]json.RawMessage
		if json.Unmarshal(envelope["tools"], &tools) != nil || len(tools) != len(req.Tools) {
			return agent.ModelResponse{}, ErrProtocol
		}
		for i, spec := range req.Tools {
			if tools[i] == nil {
				return agent.ModelResponse{}, ErrProtocol
			}
			tools[i]["parameters"] = spec.InputSchema
		}
		encoded, err := json.Marshal(tools)
		if err != nil {
			return agent.ModelResponse{}, ErrProtocol
		}
		envelope["tools"] = encoded
	}
	body, err = json.Marshal(envelope)
	if err != nil {
		return agent.ModelResponse{}, ErrProtocol
	}
	return c.transport.withStream(ctx, "responses", body, func(resp *http.Response) (agent.ModelResponse, error) {
		return readResponsesNative(ctx, resp.Body, emit, c.native)
	})
}

func (c *ResponsesClient) params(req agent.ModelRequest) (responses.ResponseNewParams, error) {
	p := responses.ResponseNewParams{Model: c.transport.model, Store: sdk.Bool(false), Background: sdk.Bool(false), MaxOutputTokens: sdk.Int(c.maxOutputTokens), Truncation: "disabled"}
	if c.native != nil {
		p.Include = []responses.ResponseIncludable{"reasoning.encrypted_content"}
	}
	items := responses.ResponseInputParam{}
	pending := map[string]bool{}
	seen := map[string]bool{}
	needUser := true
	nativeBytes := 0
	for i, m := range req.Messages {
		if m.Native != nil && (c.native == nil || m.Role != agent.RoleAssistant) {
			return p, ErrUnsupported
		}
		if m.Native != nil {
			if len(m.Native.Data) > (8<<20)-nativeBytes {
				return p, ErrLimit
			}
			nativeBytes += len(m.Native.Data)
		}
		if len(pending) > 0 && m.Role != agent.RoleTool {
			return p, ErrProtocol
		}
		switch m.Role {
		case agent.RoleSystem:
			if i != 0 || m.ToolCallID != "" || m.ToolError || len(m.ToolCalls) > 0 {
				return p, ErrProtocol
			}
			items = append(items, responses.ResponseInputItemParamOfMessage(m.Text, "system"))
		case agent.RoleUser:
			if !needUser || strings.TrimSpace(m.Text) == "" || m.ToolCallID != "" || m.ToolError || len(m.ToolCalls) > 0 {
				return p, ErrProtocol
			}
			items = append(items, responses.ResponseInputItemParamOfMessage(m.Text, "user"))
			needUser = false
		case agent.RoleAssistant:
			if needUser || m.ToolCallID != "" || m.ToolError || (m.Text == "" && len(m.ToolCalls) == 0) {
				return p, ErrProtocol
			}
			if c.native == nil && m.Text != "" {
				items = append(items, responses.ResponseInputItemParamOfMessage(m.Text, "assistant"))
			}
			for _, call := range m.ToolCalls {
				if call.ID == "" || call.Name == "" || seen[call.ID] || !responseObject(call.Arguments) {
					return p, ErrProtocol
				}
				seen[call.ID] = true
				pending[call.ID] = true
				if c.native == nil {
					items = append(items, responses.ResponseInputItemParamOfFunctionCall(call.Arguments, call.ID, call.Name))
				}
			}
			if c.native != nil {
				native, err := c.replayNative(m)
				if err != nil {
					return p, err
				}
				items = append(items, native...)
			}
			needUser = len(pending) == 0
		case agent.RoleTool:
			if !pending[m.ToolCallID] || len(m.ToolCalls) > 0 {
				return p, ErrProtocol
			}
			output := m.Text
			if m.ToolError {
				b, _ := json.Marshal(struct {
					Error string `json:"error"`
				}{m.Text})
				output = string(b)
			}
			item := responses.ResponseInputItemParamOfFunctionCallOutput(output)
			item.OfFunctionCallOutput.CallID = sdk.String(m.ToolCallID)
			items = append(items, item)
			delete(pending, m.ToolCallID)
			needUser = false
		default:
			return p, ErrProtocol
		}
	}
	if len(req.Messages) == 0 || len(pending) > 0 {
		return p, ErrProtocol
	}
	last := req.Messages[len(req.Messages)-1].Role
	if last != agent.RoleUser && last != agent.RoleTool {
		return p, ErrProtocol
	}
	p.Input.OfInputItemList = items
	for _, t := range req.Tools {
		if !responseObject(string(t.InputSchema)) {
			return p, ErrProtocol
		}
		dec := json.NewDecoder(strings.NewReader(string(t.InputSchema)))
		dec.UseNumber()
		var schema map[string]any
		if dec.Decode(&schema) != nil || schema == nil {
			return p, ErrProtocol
		}
		tool := responses.ToolParamOfFunction(t.Name, schema, false)
		tool.OfFunction.Description = sdk.String(t.Description)
		p.Tools = append(p.Tools, tool)
	}
	return p, nil
}
func responseObject(raw string) bool {
	s := strings.TrimSpace(raw)
	return len(s) > 0 && s[0] == '{' && json.Valid([]byte(s))
}
