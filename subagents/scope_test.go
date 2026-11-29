package subagents

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agent "github.com/commandoperator/cmdop-go-harness"
)

type modelFunc func(context.Context, agent.ModelRequest, func(string) error) (agent.ModelResponse, error)

func (f modelFunc) Complete(ctx context.Context, r agent.ModelRequest, emit func(string) error) (agent.ModelResponse, error) {
	return f(ctx, r, emit)
}

func fixed(text string) modelFunc {
	return func(context.Context, agent.ModelRequest, func(string) error) (agent.ModelResponse, error) {
		return agent.ModelResponse{Text: text}, nil
	}
}

func child(name string, model agent.Model) Child {
	return Child{Name: name, Description: "Reviewed child", Config: agent.Config{Model: model}}
}

func TestParentChildIsolation(t *testing.T) {
	var childEffects, parentEffects atomic.Int32
	spec := func(name string) agent.ToolSpec {
		return agent.ToolSpec{Name: name, Description: "Fixture", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`)}
	}
	childTool, err := agent.NewTool(spec("child_only"), func(context.Context, struct{}) (string, error) {
		childEffects.Add(1)
		return "child-private-intermediate", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	parentTool, err := agent.NewTool(spec("parent_only"), func(context.Context, struct{}) (string, error) {
		parentEffects.Add(1)
		return "parent-private", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var childSteps int
	ch := child("reviewer", modelFunc(func(_ context.Context, r agent.ModelRequest, emit func(string) error) (agent.ModelResponse, error) {
		childSteps++
		if len(r.Tools) != 1 || r.Tools[0].Name != "child_only" ||
			len(r.Messages) < 2 || r.Messages[0].Text != "Child instructions" || r.Messages[1].Text != "Review fixture" {
			t.Fatal("child context or tool authority leaked", r)
		}
		raw, _ := json.Marshal(r.Messages)
		if strings.Contains(string(raw), "parent-secret") || strings.Contains(string(raw), "parent-private") {
			t.Fatal("parent history leaked")
		}
		if childSteps == 1 {
			return agent.ModelResponse{ToolCalls: []agent.ToolCall{{ID: "child-1", Name: "child_only", Arguments: "{}"}}}, nil
		}
		if len(r.Messages) != 4 || !strings.Contains(r.Messages[3].Text, "child-private-intermediate") {
			t.Fatal("child tool result missing")
		}
		if err := emit("child-stream-private"); err != nil {
			return agent.ModelResponse{}, err
		}
		return agent.ModelResponse{Text: "Reviewed result"}, nil
	}))
	ch.Instructions = "Child instructions"
	ch.Config.Tools = []agent.Tool{childTool}
	cfg := Config{Children: []Child{ch}}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Children[0].Instructions = "Modified"
	cfg.Children[0].Config.Tools[0] = agent.Tool{}
	delegate, err := s.Tool()
	if err != nil {
		t.Fatal(err)
	}
	var parentSteps int
	p, err := agent.New(agent.Config{Tools: []agent.Tool{parentTool, delegate}, Model: modelFunc(func(_ context.Context, r agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
		parentSteps++
		if len(r.Tools) != 2 || r.Tools[0].Name != "parent_only" || r.Tools[1].Name != "delegate" {
			t.Fatal("unexpected parent tools")
		}
		if parentSteps == 1 {
			return agent.ModelResponse{ToolCalls: []agent.ToolCall{
				{ID: "p1", Name: "delegate", Arguments: `{"child":"missing","task":"never run"}`},
				{ID: "p2", Name: "delegate", Arguments: `{"child":"reviewer","task":"Review fixture"}`},
			}}, nil
		}
		if len(r.Messages) != 5 || !r.Messages[3].ToolError || r.Messages[4].ToolError {
			t.Fatal("unexpected delegation outcomes", r.Messages)
		}
		raw := r.Messages[4].Text
		if strings.Contains(raw, "child-private") || strings.Contains(raw, "child-stream-private") {
			t.Fatal("child history leaked")
		}
		var result Result
		if err := json.Unmarshal([]byte(raw), &result); err != nil || result != (Result{Child: "reviewer", Text: "Reviewed result", Steps: 2, ToolCalls: 1}) {
			t.Fatal(result, err)
		}
		return agent.ModelResponse{Text: "Parent done"}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	var parentEvents []agent.Event
	r, err := p.Run(context.Background(), agent.Request{Prompt: "parent-secret", History: []agent.Message{{Role: agent.RoleSystem, Text: "Parent instructions"}}, OnEvent: func(e agent.Event) error { parentEvents = append(parentEvents, e); return nil }})
	if err != nil || r.Text != "Parent done" || childEffects.Load() != 1 || parentEffects.Load() != 0 || childSteps != 2 {
		t.Fatal(r, err)
	}
	for _, e := range parentEvents {
		if e.Text == "child-stream-private" || e.ToolName == "child_only" {
			t.Fatal("child event leaked")
		}
	}
	if s.Stats() != (Stats{Started: 1, Succeeded: 1, ReservedSteps: 4, ReservedToolCalls: 8}) {
		t.Fatal(s.Stats())
	}
}

func TestBudgetReservationsAndFailureRedaction(t *testing.T) {
	var calls atomic.Int32
	bad := child("broken", modelFunc(func(context.Context, agent.ModelRequest, func(string) error) (agent.ModelResponse, error) {
		calls.Add(1)
		return agent.ModelResponse{Text: "private-partial"}, errors.New("private-remote-error")
	}))
	good := child("good", fixed("ok"))
	s, err := New(Config{Children: []Child{bad, good}, MaxRuns: 4, MaxTotalSteps: 8, MaxTotalToolCalls: 16})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := s.Run(context.Background(), "broken", "fixture"); !errors.Is(err, ErrChildFailed) || r != (Result{}) {
		t.Fatal(r, err)
	}
	if _, err := s.Run(context.Background(), "missing", "fixture"); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	if _, err := s.Run(context.Background(), "good", " "); !errors.Is(err, ErrTask) {
		t.Fatal(err)
	}
	if r, err := s.Run(context.Background(), "good", "fixture"); err != nil || r.Text != "ok" {
		t.Fatal(r, err)
	}
	if _, err := s.Run(context.Background(), "good", "fixture"); !errors.Is(err, ErrBudget) {
		t.Fatal(err)
	}
	if s.Stats() != (Stats{Started: 2, Succeeded: 1, Failed: 1, ReservedSteps: 8, ReservedToolCalls: 16}) || calls.Load() != 1 {
		t.Fatal(s.Stats())
	}
}

func TestRunAndToolCallCeilings(t *testing.T) {
	for _, tc := range []struct {
		name               string
		runs, steps, calls int
	}{
		{"runs", 1, 16, 32}, {"steps", 4, 4, 32}, {"tools", 4, 16, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := New(Config{Children: []Child{child("one", fixed("ok"))}, MaxRuns: tc.runs, MaxTotalSteps: tc.steps, MaxTotalToolCalls: tc.calls})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.Run(context.Background(), "one", "fixture"); err != nil {
				t.Fatal(err)
			}
			if _, err = s.Run(context.Background(), "one", "fixture"); !errors.Is(err, ErrBudget) {
				t.Fatal(err)
			}
			if s.Stats().Started != 1 {
				t.Fatal(s.Stats())
			}
		})
	}
	var effects atomic.Int32
	tool, err := agent.NewTool(agent.ToolSpec{Name: "effect", Description: "fixture", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, struct{}) (string, error) { effects.Add(1); return "done", nil })
	if err != nil {
		t.Fatal(err)
	}
	ch := child("one", modelFunc(func(context.Context, agent.ModelRequest, func(string) error) (agent.ModelResponse, error) {
		return agent.ModelResponse{ToolCalls: []agent.ToolCall{{ID: "1", Name: "effect", Arguments: "{}"}}}, nil
	}))
	ch.Config.Tools = []agent.Tool{tool}
	ch.Config.MaxSteps = 1
	s, err := New(Config{Children: []Child{ch}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Run(context.Background(), "one", "fixture"); !errors.Is(err, ErrChildFailed) || effects.Load() != 0 {
		t.Fatal(err, effects.Load())
	}
}

func TestCancellationBusyAndDeadline(t *testing.T) {
	entered := make(chan struct{})
	ch := child("slow", modelFunc(func(ctx context.Context, _ agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
		close(entered)
		<-ctx.Done()
		return agent.ModelResponse{Text: "must not return"}, nil
	}))
	s, err := New(Config{Children: []Child{ch}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		r, err := s.Run(ctx, "slow", "fixture")
		if r != (Result{}) {
			done <- errors.New("partial result leaked")
			return
		}
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("child not entered")
	}
	if !s.Stats().Active {
		t.Fatal("missing active state")
	}
	if _, err = s.Run(context.Background(), "slow", "second"); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("child did not stop")
	}
	if s.Stats() != (Stats{Started: 1, Failed: 1, ReservedSteps: 4, ReservedToolCalls: 8}) {
		t.Fatal(s.Stats())
	}
	if _, err = s.Run(ctx, "slow", "already canceled"); !errors.Is(err, context.Canceled) || s.Stats().Started != 1 {
		t.Fatal(err, s.Stats())
	}
	deadlineChild := child("slow", modelFunc(func(ctx context.Context, _ agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
		<-ctx.Done()
		return agent.ModelResponse{}, ctx.Err()
	}))
	deadlineScope, err := New(Config{Children: []Child{deadlineChild}, Timeout: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = deadlineScope.Run(context.Background(), "slow", "fixture"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestNestedDelegationAcrossScopes(t *testing.T) {
	inner, err := New(Config{Children: []Child{child("inner", fixed("should not run"))}})
	if err != nil {
		t.Fatal(err)
	}
	outerChild := child("outer", modelFunc(func(ctx context.Context, _ agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
		if _, err := inner.Run(ctx, "inner", "nested"); !errors.Is(err, ErrNested) {
			t.Fatal(err)
		}
		return agent.ModelResponse{Text: "outer result"}, nil
	}))
	outer, err := New(Config{Children: []Child{outerChild}})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := outer.Run(context.Background(), "outer", "fixture"); err != nil || r.Text != "outer result" || inner.Stats().Started != 0 {
		t.Fatal(r, err, inner.Stats())
	}
}

func TestOutputLimitsAndToolRedaction(t *testing.T) {
	for _, text := range []string{strings.Repeat("x", maxOutputBytes+1), strings.Repeat("<", maxOutputBytes), string([]byte{0xff}), "bad\x00"} {
		s, err := New(Config{Children: []Child{child("one", fixed(text))}})
		if err != nil {
			t.Fatal(err)
		}
		if r, err := s.Run(context.Background(), "one", "fixture"); !errors.Is(err, ErrOutput) || r != (Result{}) || s.Stats().Failed != 1 {
			t.Fatal(err, s.Stats())
		}
	}
	ch := child("one", modelFunc(func(context.Context, agent.ModelRequest, func(string) error) (agent.ModelResponse, error) {
		return agent.ModelResponse{}, errors.New("private fixture failure")
	}))
	s, err := New(Config{Children: []Child{ch}})
	if err != nil {
		t.Fatal(err)
	}
	tool, err := s.Tool()
	if err != nil {
		t.Fatal(err)
	}
	step := 0
	p, err := agent.New(agent.Config{Tools: []agent.Tool{tool}, Model: modelFunc(func(_ context.Context, r agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
		step++
		if step == 1 {
			return agent.ModelResponse{ToolCalls: []agent.ToolCall{{ID: "1", Name: "delegate", Arguments: `{"child":"one","task":"fixture"}`}}}, nil
		}
		last := r.Messages[len(r.Messages)-1]
		if !last.ToolError || last.Text != "tool execution failed" {
			t.Fatal(last)
		}
		return agent.ModelResponse{Text: "handled"}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := p.Run(context.Background(), agent.Request{Prompt: "fixture"}); err != nil || r.Text != "handled" {
		t.Fatal(r, err)
	}
}

func TestInvalidConfigAndTask(t *testing.T) {
	good := child("good", fixed("ok"))
	badName := good
	badName.Name = "Bad name"
	badDescription := good
	badDescription.Description = " "
	badInstructions := good
	badInstructions.Instructions = strings.Repeat("x", maxInstruction+1)
	badModel := good
	badModel.Config.Model = nil
	badStep := good
	badStep.Config.MaxSteps = maxChildSteps + 1
	badCalls := good
	badCalls.Config.MaxToolCalls = maxChildToolCalls + 1
	for _, cfg := range []Config{
		{}, {Children: []Child{good, good}}, {Children: []Child{badName}},
		{Children: []Child{badDescription}}, {Children: []Child{badInstructions}},
		{Children: []Child{badModel}}, {Children: []Child{badStep}}, {Children: []Child{badCalls}},
		{Children: []Child{good}, MaxRuns: 17}, {Children: []Child{good}, MaxRuns: -1},
		{Children: []Child{good}, MaxTotalSteps: 3}, {Children: []Child{good}, MaxTotalToolCalls: 7},
		{Children: []Child{good}, Timeout: -time.Second}, {Children: []Child{good}, Timeout: 3 * time.Minute},
	} {
		if s, err := New(cfg); s != nil || !errors.Is(err, ErrConfig) {
			t.Fatal(s, err)
		}
	}
	s, err := New(Config{Children: []Child{good}})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{"", strings.Repeat("é", maxTaskBytes), string([]byte{0xff}), "bad\x00"} {
		if _, err := s.Run(context.Background(), "good", task); !errors.Is(err, ErrTask) {
			t.Fatal(err)
		}
	}
	if s.Stats().Started != 0 {
		t.Fatal(s.Stats())
	}
	var nilScope *Scope
	if _, err := nilScope.Tool(); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
	if _, err := nilScope.Run(context.Background(), "good", "fixture"); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
}
