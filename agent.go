package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/commandoperator/cmdop-go-harness/internal/nativepayload"
)

var (
	ErrToolLimit       = errors.New("agent: tool call limit reached")
	ErrStepLimit       = errors.New("agent: model step limit reached")
	ErrInvalidHistory  = errors.New("agent: invalid or incomplete conversation history")
	ErrInvalidResponse = errors.New("agent: invalid model response")
)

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

// Agent executes model calls and explicitly registered tools in sequence.
// A run owns its conversation; concurrent runs require concurrency-safe
// implementations of the supplied model and tool handlers.
type Agent struct {
	model         Model
	tools         map[string]Tool
	specs         []ToolSpec
	maxSteps      int
	maxToolCalls  int
	nativeFormat  string
	finalVerifier Verifier
}

// New constructs an agent without discovering credentials, starting processes,
// accessing the filesystem, or registering implicit tools.
func New(cfg Config) (*Agent, error) {
	if nilCapability(cfg.Model) {
		return nil, errors.New("agent: model is required")
	}
	if cfg.MaxSteps < 0 || cfg.MaxToolCalls < 0 {
		return nil, errors.New("agent: limits must not be negative")
	}
	if cfg.MaxSteps == 0 {
		cfg.MaxSteps = 8
	}
	if cfg.MaxToolCalls == 0 {
		cfg.MaxToolCalls = 32
	}
	if cfg.FinalVerifier != nil && nilCapability(cfg.FinalVerifier) {
		return nil, errors.New("agent: invalid final verifier")
	}
	a := &Agent{model: cfg.Model, tools: make(map[string]Tool), maxSteps: cfg.MaxSteps, maxToolCalls: cfg.MaxToolCalls, finalVerifier: cfg.FinalVerifier}
	if native, ok := cfg.Model.(NativeHistoryModel); ok {
		a.nativeFormat = native.NativeHistoryFormat()
		if a.nativeFormat != "" && !nativepayload.ValidFormat(a.nativeFormat) {
			return nil, errors.New("agent: invalid native history format")
		}
	}
	for _, tool := range cfg.Tools {
		name := tool.spec.Name
		if tool.invoke == nil {
			return nil, errors.New("agent: uninitialized tool")
		}
		if _, exists := a.tools[name]; exists {
			return nil, fmt.Errorf("agent: duplicate tool %q", name)
		}
		a.tools[name] = tool
		a.specs = append(a.specs, tool.spec)
	}
	return a, nil
}

// Run executes a bounded turn. The model's final text is authoritative;
// streamed text is incremental display data, not an additional message.
func (a *Agent) Run(ctx context.Context, req Request) (Result, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return Result{}, errors.New("agent: empty prompt")
	}
	ids, err := historyIDs(req.History)
	if err != nil {
		return Result{}, err
	}
	nativeBytes, err := historyNativeBytes(req.History, a.nativeFormat)
	if err != nil {
		return Result{}, err
	}
	result := Result{Messages: cloneMessages(req.History)}
	result.Messages = append(result.Messages, Message{Role: RoleUser, Text: req.Prompt})
	emit := func(event Event) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if req.OnEvent != nil {
			if err := req.OnEvent(event); err != nil {
				return fmt.Errorf("agent: event observer: %w", err)
			}
		}
		return ctx.Err()
	}
	for result.Steps < a.maxSteps {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		result.Steps++
		var observerErr error
		response, err := a.model.Complete(ctx, ModelRequest{
			Messages: cloneMessages(result.Messages),
			Tools:    cloneSpecs(a.specs),
		}, func(text string) error {
			if observerErr == nil {
				observerErr = emit(Event{Kind: EventText, Text: text})
			}
			return observerErr
		})
		if observerErr != nil {
			return result, observerErr
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if err != nil {
			return result, fmt.Errorf("agent: model: %w", err)
		}
		if response.Usage != nil {
			result.Usage = append(result.Usage, StepUsage{Step: result.Steps, Usage: *response.Usage})
		}
		n, ok := nativeSize(response.Native, a.nativeFormat)
		if !ok || n > maxNativeHistoryBytes-nativeBytes {
			return result, ErrInvalidResponse
		}
		nativeBytes += n
		if len(response.ToolCalls) > a.maxToolCalls-result.ToolCalls {
			return result, ErrToolLimit
		}
		if err := validateCalls(response.ToolCalls, ids); err != nil {
			return result, err
		}
		if len(response.ToolCalls) == 0 && strings.TrimSpace(response.Text) == "" {
			return result, ErrInvalidResponse
		}
		// Do not start an effect if there is no budget to process its result.
		if len(response.ToolCalls) > 0 && result.Steps == a.maxSteps {
			return result, ErrStepLimit
		}
		result.Messages = append(result.Messages, Message{
			Role: RoleAssistant, Text: response.Text,
			ToolCalls: append([]ToolCall(nil), response.ToolCalls...),
			Native:    cloneNative(response.Native),
		})
		if len(response.ToolCalls) == 0 {
			result.Text = response.Text
			if a.finalVerifier != nil {
				if err := ctx.Err(); err != nil {
					return result, err
				}
				report, err := a.finalVerifier.Verify(ctx)
				if validVerification(report) {
					result.Verification = cloneVerification(report)
				}
				if ctx.Err() != nil {
					return result, ctx.Err()
				}
				if err != nil {
					return result, ErrVerificationUnavailable
				}
				if result.Verification == nil {
					return result, ErrInvalidVerification
				}
				if !result.Verification.Passed() {
					return result, ErrVerificationFailed
				}
			}
			return result, nil
		}
		for _, call := range response.ToolCalls {
			if err := emit(Event{Kind: EventToolStarted, ToolName: call.Name, ToolCallID: call.ID}); err != nil {
				return result, err
			}
			result.ToolCalls++
			content, failed := "unknown tool", true
			if tool, ok := a.tools[call.Name]; ok {
				content, failed = tool.invoke(ctx, call.Arguments)
			}
			result.Messages = append(result.Messages, Message{
				Role: RoleTool, Text: content, ToolCallID: call.ID, ToolError: failed,
			})
			if err := emit(Event{Kind: EventToolFinished, ToolName: call.Name, ToolCallID: call.ID, ToolError: failed}); err != nil {
				return result, err
			}
		}
	}
	return result, ErrStepLimit
}

func nilCapability(m any) bool {
	if m == nil {
		return true
	}
	v := reflect.ValueOf(m)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

func cloneMessages(messages []Message) []Message {
	out := append([]Message(nil), messages...)
	for i := range out {
		out[i].ToolCalls = append([]ToolCall(nil), out[i].ToolCalls...)
		out[i].Native = cloneNative(out[i].Native)
	}
	return out
}

func cloneSpecs(specs []ToolSpec) []ToolSpec {
	out := append([]ToolSpec(nil), specs...)
	for i := range out {
		out[i].InputSchema = append(json.RawMessage(nil), out[i].InputSchema...)
	}
	return out
}
