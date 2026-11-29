// Package toolcall implements the private validation and invocation path of a
// caller-registered typed tool. The public agent package owns tool authority.
package toolcall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// MaxBytes bounds encoded schemas, arguments, and results.
const MaxBytes = 64 << 10

// Bind compiles the caller-reviewed schema and returns a synchronous invocation.
// The caller must supply a redaction function for handler errors.
func Bind[In, Out any](rawSchema json.RawMessage, handler func(context.Context, In) (Out, error), failureMessage func(error) string) (func(context.Context, string) (string, bool), error) {
	schema, err := compileToolSchema(string(rawSchema))
	if err != nil {
		return nil, err
	}
	if handler == nil {
		return nil, errors.New("agent: nil tool handler")
	}
	return func(ctx context.Context, raw string) (string, bool) {
		if len(raw) > MaxBytes {
			return "tool arguments exceed size limit", true
		}
		raw = strings.TrimSpace(raw)
		if len(raw) == 0 || raw[0] != '{' || !boundedToolJSON(raw) {
			return "invalid tool arguments: expected a JSON object", true
		}
		if ctx.Err() != nil {
			return "tool execution canceled", true
		}
		if !validateToolArguments(schema, raw) {
			return "invalid tool arguments: input does not match the tool schema", true
		}
		if ctx.Err() != nil {
			return "tool execution canceled", true
		}
		var in In
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return "invalid tool arguments: fields or types do not match", true
		}
		if ctx.Err() != nil {
			return "tool execution canceled", true
		}
		out, err := handler(ctx, in)
		if err != nil {
			return failureMessage(err), true
		}
		data, err := json.Marshal(out)
		if err != nil {
			return "tool result cannot be encoded as JSON", true
		}
		if len(data) > MaxBytes {
			return fmt.Sprintf("tool result exceeds %d bytes", MaxBytes), true
		}
		return string(data), false
	}, nil
}
