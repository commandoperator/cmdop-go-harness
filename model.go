package agent

import "context"

// ModelRequest is an isolated snapshot of the conversation and available tools.
type ModelRequest struct {
	Messages []Message
	Tools    []ToolSpec
}

// Usage reports provider-supplied token counts for one completion.
// A nil usage pointer means usage is unknown, not zero.
type Usage struct {
	InputTokens  int64
	OutputTokens int64
	TotalTokens  int64
}

// StepUsage associates reported usage with its one-based model step.
type StepUsage struct {
	Step  int
	Usage Usage
}

// ModelResponse is the complete assistant response, including any tool calls.
type ModelResponse struct {
	Text      string
	ToolCalls []ToolCall
	Usage     *Usage
	Native    *NativeHistory // Optional same-provider assistant data.
}

// Model is the provider boundary. Complete must honor context cancellation and
// may emit text incrementally. Calls to emit must be synchronous and serial,
// must stop after an error, and must not outlive Complete.
type Model interface {
	Complete(ctx context.Context, req ModelRequest, emit func(string) error) (ModelResponse, error)
}

// NativeHistoryModel is an optional Model capability. A nonempty format
// opts into retaining and accepting assistant metadata of exactly that format.
// The model must validate the provider context and payload before network use.
type NativeHistoryModel interface {
	NativeHistoryFormat() string
}
