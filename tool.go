package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const maxToolBytes = 64 << 10

var toolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Tool is a caller-defined, typed operation. Construct one with NewTool.
type Tool struct {
	spec   ToolSpec
	invoke func(context.Context, string) (string, bool)
}

// NewTool builds a typed operation with an explicit model-facing input schema.
// JSON arguments must be an object; struct decoding rejects unknown fields.
// Top-level required members are checked; the handler remains responsible
// for other schema constraints and semantic validation.
// Handler errors are deliberately not exposed verbatim to the model.
func NewTool[In, Out any](spec ToolSpec, handler func(context.Context, In) (Out, error)) (Tool, error) {
	if !toolNamePattern.MatchString(spec.Name) || strings.TrimSpace(spec.Description) == "" {
		return Tool{}, errors.New("agent: invalid tool name or empty description")
	}
	var schema struct {
		Type     string   `json:"type"`
		Required []string `json:"required"`
	}
	if len(spec.InputSchema) > maxToolBytes || json.Unmarshal(spec.InputSchema, &schema) != nil || !uniqueJSON(string(spec.InputSchema)) || schema.Type != "object" {
		return Tool{}, errors.New("agent: tool input schema must declare an object")
	}
	if handler == nil {
		return Tool{}, errors.New("agent: nil tool handler")
	}
	spec.InputSchema = append(json.RawMessage(nil), spec.InputSchema...)
	return Tool{
		spec: spec,
		invoke: func(ctx context.Context, raw string) (string, bool) {
			if len(raw) > maxToolBytes {
				return "tool arguments exceed size limit", true
			}
			raw = strings.TrimSpace(raw)
			if len(raw) == 0 || raw[0] != '{' || !json.Valid([]byte(raw)) || !uniqueJSON(raw) {
				return "invalid tool arguments: expected a JSON object", true
			}
			if ctx.Err() != nil {
				return "tool execution canceled", true
			}
			if len(schema.Required) != 0 {
				var fields map[string]json.RawMessage
				if err := json.Unmarshal([]byte(raw), &fields); err != nil {
					return "invalid tool arguments", true
				}
				for _, name := range schema.Required {
					if _, ok := fields[name]; !ok {
						return "invalid tool arguments: required field missing", true
					}
				}
			}
			var in In
			dec := json.NewDecoder(strings.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&in); err != nil {
				return "invalid tool arguments: fields or types do not match", true
			}
			if ctx.Err() != nil {
				return "tool execution canceled", true
			}
			out, err := handler(ctx, in)
			if err != nil {
				return "tool execution failed", true
			}
			data, err := json.Marshal(out)
			if err != nil {
				return "tool result cannot be encoded as JSON", true
			}
			if len(data) > maxToolBytes {
				return fmt.Sprintf("tool result exceeds %d bytes", maxToolBytes), true
			}
			return string(data), false
		},
	}, nil
}
