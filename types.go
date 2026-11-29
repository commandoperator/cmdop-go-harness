// Package agent provides an embeddable model-and-tool runtime.
package agent

import (
	"context"
	"encoding/json"
)

// Role describes a message's position in a conversation.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message contains text, an assistant's tool calls, or a tool's response.
type Message struct {
	Role       Role
	Text       string
	ToolCalls  []ToolCall
	ToolCallID string
	ToolError  bool
	Native     *NativeHistory // Assistant-only, for the declaring model format.
}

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

type EventKind string

const (
	EventText         EventKind = "text"
	EventToolStarted  EventKind = "tool_started"
	EventToolFinished EventKind = "tool_finished"
)

// Event intentionally omits tool arguments and results.
type Event struct {
	Kind       EventKind
	Text       string
	ToolName   string
	ToolCallID string
	ToolError  bool
}

// Config defines an agent. Only explicitly supplied tools can be invoked.
type Config struct {
	Model Model
	Tools []Tool
	// FinalVerifier optionally runs after the model's final response. A run
	// succeeds only if its evidence passes. It is explicitly caller-owned.
	FinalVerifier Verifier
	MaxSteps      int // Zero selects the default of eight model calls.
	MaxToolCalls  int // Zero selects the default of 32 tool calls per run.
}

// Request starts a turn, optionally continuing a complete conversation.
// OnEvent is synchronous; an error stops the run. Callbacks must not block
// indefinitely and must arrange their own cancellation if they perform I/O.
type Request struct {
	Prompt  string
	History []Message
	OnEvent func(Event) error
}

// Result retains messages even when a run stops with an error. Partial history
// is diagnostic evidence, not a guarantee that retrying a tool is safe.
type Result struct {
	Text         string
	Messages     []Message
	Steps        int
	ToolCalls    int
	Usage        []StepUsage         // Only steps with reported usage; missing steps are unknown.
	Verification *VerificationReport // Nil when no final gate returned valid evidence.
}
