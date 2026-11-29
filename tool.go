package agent

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/commandoperator/cmdop-go-harness/internal/toolcall"
)

const maxToolBytes = toolcall.MaxBytes

var toolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ToolCall identifies a requested invocation. Arguments holds raw JSON text.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// ToolSpec describes a tool to a model. InputSchema is a caller-owned JSON
// Schema with root type object; NewTool compiles and enforces it.
type ToolSpec struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}

// Tool is a caller-defined, typed operation. Construct one with NewTool.
type Tool struct {
	spec   ToolSpec
	invoke func(context.Context, string) (string, bool)
}

// ToolFailure explicitly opts a short, safe recovery message into model-facing
// output. Never include secrets, raw filesystem errors or untrusted data.
// Other handler errors remain redacted.
type ToolFailure struct {
	Message string
}

func (e *ToolFailure) Error() string {
	if e == nil {
		return "tool execution failed"
	}
	return e.Message
}

func toolFailureMessage(err error) string {
	var safe *ToolFailure
	if errors.As(err, &safe) && safe != nil &&
		len(safe.Message) <= 512 && strings.TrimSpace(safe.Message) != "" &&
		utf8.ValidString(safe.Message) && strings.IndexFunc(safe.Message, unicode.IsControl) < 0 {
		return safe.Message
	}
	return "tool execution failed"
}

// NewTool builds a typed operation with an explicit model-facing input schema.
// JSON arguments must be an object; struct decoding rejects unknown fields.
// The caller-owned JSON Schema is compiled once and checked before typed
// decoding. Handlers remain responsible for semantic validation and authority.
// Handler errors are not exposed verbatim unless explicitly marked ToolFailure.
func NewTool[In, Out any](spec ToolSpec, handler func(context.Context, In) (Out, error)) (Tool, error) {
	if !toolNamePattern.MatchString(spec.Name) || strings.TrimSpace(spec.Description) == "" {
		return Tool{}, errors.New("agent: invalid tool name or empty description")
	}
	if len(spec.InputSchema) > maxToolBytes {
		return Tool{}, errors.New("agent: tool input schema exceeds size limit")
	}
	invoke, err := toolcall.Bind(spec.InputSchema, handler, toolFailureMessage)
	if err != nil {
		return Tool{}, err
	}
	spec.InputSchema = append(json.RawMessage(nil), spec.InputSchema...)
	return Tool{spec: spec, invoke: invoke}, nil
}
