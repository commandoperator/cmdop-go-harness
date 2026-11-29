package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

type modelFunc func(context.Context, ModelRequest, func(string) error) (ModelResponse, error)

func (f modelFunc) Complete(ctx context.Context, req ModelRequest, emit func(string) error) (ModelResponse, error) {
	return f(ctx, req, emit)
}

type addInput struct {
	A int `json:"a"`
	B int `json:"b"`
}

func addTool(t *testing.T, handler func(context.Context, addInput) (int, error)) Tool {
	t.Helper()
	tool, err := NewTool(ToolSpec{
		Name: "add", Description: "Add two numbers",
		InputSchema: []byte(`{"type":"object","properties":{"a":{"type":"integer"},"b":{"type":"integer"}},"required":["a","b"]}`),
	}, handler)
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func toolCall(id, name, args string) ModelResponse {
	return ModelResponse{ToolCalls: []ToolCall{{ID: id, Name: name, Arguments: args}}}
}

func newAgent(t *testing.T, cfg Config) *Agent {
	t.Helper()
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestToolRoundTripAndContinuation(t *testing.T) {
	tool := addTool(t, func(_ context.Context, in addInput) (int, error) {
		return in.A + in.B, nil
	})
	model := modelFunc(func(_ context.Context, req ModelRequest, emit func(string) error) (ModelResponse, error) {
		last := req.Messages[len(req.Messages)-1]
		if len(req.Tools) != 1 || req.Tools[0].Name != "add" {
			t.Fatalf("unexpected tools: %v", req.Tools)
		}
		switch last.Role {
		case RoleTool:
			if last.Text != "5" || last.ToolError || last.ToolCallID != "sum-1" {
				t.Fatalf("unexpected tool result: %+v", last)
			}
			if err := emit("Five"); err != nil {
				return ModelResponse{}, err
			}
			return ModelResponse{Text: "Five"}, nil
		case RoleUser:
			if last.Text == "again" {
				if len(req.Messages) != 5 {
					t.Fatalf("continuation lost history: %v", req.Messages)
				}
				return ModelResponse{Text: "Five again"}, nil
			}
			return toolCall("sum-1", "add", `{"a":2,"b":3}`), nil
		}
		t.Fatalf("unexpected message: %+v", last)
		return ModelResponse{}, nil
	})
	a := newAgent(t, Config{Model: model, Tools: []Tool{tool}})
	var events []EventKind
	res, err := a.Run(context.Background(), Request{Prompt: "add 2 and 3", OnEvent: func(e Event) error {
		events = append(events, e.Kind)
		return nil
	}})
	if err != nil || res.Text != "Five" || res.Steps != 2 || res.ToolCalls != 1 || len(res.Messages) != 4 {
		t.Fatalf("result=%+v error=%v", res, err)
	}
	if len(events) != 3 || events[0] != EventToolStarted || events[1] != EventToolFinished || events[2] != EventText {
		t.Fatalf("events: %v", events)
	}
	next, err := a.Run(context.Background(), Request{Prompt: "again", History: res.Messages})
	if err != nil || next.Text != "Five again" || len(res.Messages) != 4 {
		t.Fatalf("continuation=%+v error=%v", next, err)
	}
}

func TestBadArgumentsAndUnknownToolsDoNotExecute(t *testing.T) {
	for i, tc := range []struct {
		name string
		args string
	}{
		{"add", "null"},
		{"add", "[]"},
		{"add", `{"a":"bad","b":2}`},
		{"add", `{"a":1,"extra":2}`},
		{"add", `{} {}`},
		{"add", `{"a":1,"a":2,"b":3}`},
		{"add", `{"a":1}`},
		{"add", strings.Repeat(" ", maxToolBytes) + `{"a":1,"b":2}`},
		{"missing", "{}"},
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.name, i), func(t *testing.T) {
			tool := addTool(t, func(context.Context, addInput) (int, error) {
				t.Fatal("unexpected execution")
				return 0, nil
			})
			model := modelFunc(func(_ context.Context, req ModelRequest, _ func(string) error) (ModelResponse, error) {
				last := req.Messages[len(req.Messages)-1]
				if last.Role == RoleUser {
					return toolCall("1", tc.name, tc.args), nil
				}
				if !last.ToolError {
					t.Fatalf("expected tool error: %+v", last)
				}
				return ModelResponse{Text: "could not execute"}, nil
			})
			a := newAgent(t, Config{Model: model, Tools: []Tool{tool}})
			res, err := a.Run(context.Background(), Request{Prompt: "try"})
			if err != nil || res.ToolCalls != 1 || res.Text != "could not execute" {
				t.Fatalf("%+v %v", res, err)
			}
		})
	}
}

func TestLimitsAndDuplicateCallsStopBeforeEffects(t *testing.T) {
	for _, tc := range []struct {
		name     string
		steps    int
		tools    int
		response ModelResponse
		want     error
	}{
		{"step", 1, 32, toolCall("1", "add", "{}"), ErrStepLimit},
		{"tool", 8, 1, ModelResponse{ToolCalls: []ToolCall{{ID: "1", Name: "add"}, {ID: "2", Name: "add"}}}, ErrToolLimit},
		{"duplicate", 8, 32, ModelResponse{ToolCalls: []ToolCall{{ID: "1", Name: "add"}, {ID: "1", Name: "add"}}}, ErrInvalidResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := addTool(t, func(context.Context, addInput) (int, error) {
				t.Fatal("unexpected execution")
				return 0, nil
			})
			a := newAgent(t, Config{Tools: []Tool{tool}, MaxSteps: tc.steps, MaxToolCalls: tc.tools, Model: modelFunc(func(context.Context, ModelRequest, func(string) error) (ModelResponse, error) {
				return tc.response, nil
			})})
			res, err := a.Run(context.Background(), Request{Prompt: "try"})
			if !errors.Is(err, tc.want) || res.ToolCalls != 0 {
				t.Fatalf("%+v %v", res, err)
			}
		})
	}
}

func TestObserverErrorAndCancellation(t *testing.T) {
	stop := errors.New("stop")
	tool := addTool(t, func(context.Context, addInput) (int, error) {
		t.Fatal("unexpected execution")
		return 0, nil
	})
	a := newAgent(t, Config{Tools: []Tool{tool}, Model: modelFunc(func(_ context.Context, _ ModelRequest, emit func(string) error) (ModelResponse, error) {
		_ = emit("partial")
		return toolCall("1", "add", "{}"), nil
	})})
	res, err := a.Run(context.Background(), Request{Prompt: "try", OnEvent: func(Event) error { return stop }})
	if !errors.Is(err, stop) || res.ToolCalls != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err = a.Run(ctx, Request{Prompt: "try"})
	if !errors.Is(err, context.Canceled) || res.Steps != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestToolErrorsAreRedactedAndPartialHistoryRejected(t *testing.T) {
	tool := addTool(t, func(context.Context, addInput) (int, error) {
		return 0, errors.New("private-handler-detail")
	})
	model := modelFunc(func(_ context.Context, req ModelRequest, _ func(string) error) (ModelResponse, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Role == RoleUser {
			return toolCall("1", "add", `{"a":1,"b":2}`), nil
		}
		if !last.ToolError || strings.Contains(last.Text, "private-handler-detail") {
			t.Fatalf("unredacted result: %+v", last)
		}
		return ModelResponse{Text: "failed"}, nil
	})
	a := newAgent(t, Config{Model: model, Tools: []Tool{tool}})
	res, err := a.Run(context.Background(), Request{Prompt: "try"})
	if err != nil || res.Text != "failed" {
		t.Fatalf("%+v %v", res, err)
	}
	_, err = a.Run(context.Background(), Request{Prompt: "retry", History: res.Messages[:2]})
	if !errors.Is(err, ErrInvalidHistory) {
		t.Fatalf("expected invalid history, got %v", err)
	}
	_, err = a.Run(context.Background(), Request{Prompt: "retry", History: res.Messages})
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected duplicate call ID rejection, got %v", err)
	}
}

func TestConcurrentRunsAndRequestIsolation(t *testing.T) {
	tool := addTool(t, func(_ context.Context, in addInput) (int, error) { return in.A + in.B, nil })
	a := newAgent(t, Config{Tools: []Tool{tool}, Model: modelFunc(func(_ context.Context, req ModelRequest, _ func(string) error) (ModelResponse, error) {
		if req.Tools[0].InputSchema[0] != '{' {
			t.Error("shared schema mutated")
		}
		req.Tools[0].InputSchema[0] = '!'
		text := req.Messages[0].Text
		req.Messages[0].Text = "mutated"
		return ModelResponse{Text: text}, nil
	})})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Go(func() {
			res, err := a.Run(context.Background(), Request{Prompt: "isolated"})
			if err != nil || res.Text != "isolated" || res.Messages[0].Text != "isolated" {
				t.Errorf("%+v %v", res, err)
			}
		})
	}
	wg.Wait()
}

func TestTypedNilModelRejected(t *testing.T) {
	var model modelFunc
	if _, err := New(Config{Model: model}); err == nil {
		t.Fatal("typed nil accepted")
	}
}

func TestUsageTracksReportedSteps(t *testing.T) {
	tool := addTool(t, func(_ context.Context, in addInput) (int, error) { return in.A + in.B, nil })
	a := newAgent(t, Config{Tools: []Tool{tool}, Model: modelFunc(func(_ context.Context, req ModelRequest, _ func(string) error) (ModelResponse, error) {
		if req.Messages[len(req.Messages)-1].Role == RoleUser {
			return toolCall("1", "add", `{"a":1,"b":2}`), nil
		}
		return ModelResponse{Text: "three", Usage: &Usage{InputTokens: 10, OutputTokens: 2, TotalTokens: 12}}, nil
	})})
	r, err := a.Run(context.Background(), Request{Prompt: "add"})
	if err != nil || len(r.Usage) != 1 || r.Usage[0].Step != 2 || r.Usage[0].Usage.TotalTokens != 12 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestExplicitToolFailureMessage(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errors.New("internal-secret-detail"), "tool execution failed"},
		{fmt.Errorf("private wrapper: %w", &ToolFailure{Message: "read again"}), "read again"},
		{&ToolFailure{Message: strings.Repeat("x", 513)}, "tool execution failed"},
		{&ToolFailure{Message: "unsafe\nline"}, "tool execution failed"},
		{(*ToolFailure)(nil), "tool execution failed"},
	} {
		tool := addTool(t, func(context.Context, addInput) (int, error) { return 0, tc.err })
		result, failed := tool.invoke(context.Background(), `{"a":1,"b":2}`)
		if !failed || result != tc.want {
			t.Fatalf("result=%q failed=%v want=%q", result, failed, tc.want)
		}
	}
}
