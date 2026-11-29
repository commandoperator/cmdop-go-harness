package verify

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

func makeSuite(t *testing.T, checks ...Check) *Suite {
	t.Helper()
	s, err := New(Config{Checks: checks})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func pass(context.Context) (Outcome, error) { return Outcome{Passed: true}, nil }
func fail(context.Context) (Outcome, error) { return Outcome{}, nil }
func TestSuiteChecksAndOwnership(t *testing.T) {
	var order []string
	code := 3
	checks := []Check{
		{Name: "pass", Run: func(context.Context) (Outcome, error) {
			order = append(order, "pass")
			return Outcome{Passed: true}, nil
		}},
		{Name: "fail", Run: func(context.Context) (Outcome, error) {
			order = append(order, "fail")
			return Outcome{ExitCode: &code}, nil
		}},
		{Name: "error", Run: func(context.Context) (Outcome, error) {
			order = append(order, "error")
			return Outcome{}, errors.New("private-detail")
		}},
		{Name: "invalid", Run: func(context.Context) (Outcome, error) { return Outcome{Passed: true, ExitCode: &code}, nil }},
	}
	s := makeSuite(t, checks...)
	checks[0].Name = "mutated"
	checks[0].Run = fail
	r, err := s.Verify(context.Background())
	if err != nil || r.Passed() || strings.Join(order, ",") != "pass,fail,error" || len(r.Checks) != 4 {
		t.Fatalf("%+v %v", r, err)
	}
	for i, status := range []agent.CheckStatus{agent.CheckPassed, agent.CheckFailed, agent.CheckError, agent.CheckError} {
		if r.Checks[i].Status != status {
			t.Fatal(r)
		}
	}
	code = 99
	if r.Checks[1].ExitCode == nil || *r.Checks[1].ExitCode != 3 {
		t.Fatal("aliased exit code")
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "private-detail") {
		t.Fatal("backend error leaked")
	}
}
func TestSuiteTimeoutCancellationAndWaiting(t *testing.T) {
	s := makeSuite(t, Check{Name: "timeout", Timeout: 20 * time.Millisecond, Run: func(ctx context.Context) (Outcome, error) { <-ctx.Done(); return Outcome{Passed: true}, nil }}, Check{Name: "after", Run: pass})
	r, err := s.Verify(context.Background())
	if err != nil || r.Checks[0].Status != agent.CheckTimedOut || r.Checks[1].Status != agent.CheckPassed {
		t.Fatalf("%+v %v", r, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s = makeSuite(t, Check{Name: "cancel", Run: func(context.Context) (Outcome, error) { cancel(); return Outcome{Passed: true}, nil }}, Check{Name: "never", Run: func(context.Context) (Outcome, error) { t.Fatal("later check ran"); return Outcome{}, nil }})
	r, err = s.Verify(ctx)
	if !errors.Is(err, context.Canceled) || r.Checks[0].Status != agent.CheckCanceled || r.Checks[1].Status != agent.CheckNotRun {
		t.Fatalf("%+v %v", r, err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var n atomic.Int32
	s = makeSuite(t, Check{Name: "serial", Run: func(ctx context.Context) (Outcome, error) {
		if n.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return Outcome{Passed: true}, nil
	}})
	done := make(chan error, 1)
	go func() { _, e := s.Verify(context.Background()); done <- e }()
	<-entered
	waiting, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	r, err = s.Verify(waiting)
	close(release)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if !errors.Is(err, context.DeadlineExceeded) || r.Checks[0].Status != agent.CheckNotRun || n.Load() != 1 {
		t.Fatalf("%+v %v", r, err)
	}
}
func TestSuiteConfig(t *testing.T) {
	for _, cfg := range []Config{
		{},
		{Checks: []Check{{Name: "bad name", Run: pass}}},
		{Checks: []Check{{Name: "missing"}}},
		{Checks: []Check{{Name: "dup", Run: pass}, {Name: "dup", Run: pass}}},
		{Checks: []Check{{Name: "long", Run: pass, Timeout: maxCheckTimeout + time.Second}}},
		{Checks: []Check{{Name: "negative", Run: pass}}, Timeout: -1},
	} {
		if _, err := New(cfg); !errors.Is(err, ErrConfig) {
			t.Fatal("invalid suite accepted")
		}
	}
	var s *Suite
	if _, err := s.Tool(); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
}

type modelFunc func(context.Context, agent.ModelRequest, func(string) error) (agent.ModelResponse, error)

func (f modelFunc) Complete(ctx context.Context, r agent.ModelRequest, e func(string) error) (agent.ModelResponse, error) {
	return f(ctx, r, e)
}
func TestVerificationToolFixedChecksAndFinalGate(t *testing.T) {
	state := false
	count := 0
	s := makeSuite(t, Check{Name: "project-tests", Run: func(context.Context) (Outcome, error) { count++; return Outcome{Passed: state}, nil }})
	tool, err := s.Tool()
	if err != nil {
		t.Fatal(err)
	}
	step := 0
	model := modelFunc(func(_ context.Context, r agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
		step++
		last := r.Messages[len(r.Messages)-1]
		switch step {
		case 1:
			return agent.ModelResponse{ToolCalls: []agent.ToolCall{{ID: "bad", Name: "verify_project", Arguments: "{\"command\":\"unapproved\"}"}}}, nil
		case 2:
			if !last.ToolError || count != 0 {
				t.Fatal("arbitrary command accepted")
			}
			return agent.ModelResponse{ToolCalls: []agent.ToolCall{{ID: "check", Name: "verify_project", Arguments: "{}"}}}, nil
		case 3:
			var out ToolResult
			if last.ToolError || json.Unmarshal([]byte(last.Text), &out) != nil || !out.Complete || out.Passed || out.Report.Checks[0].Status != agent.CheckFailed || count != 1 {
				t.Fatal(last)
			}
			// A model claiming success cannot bypass the configured final verifier.
			return agent.ModelResponse{Text: "done"}, nil
		default:
			t.Fatal("unexpected model call")
			return agent.ModelResponse{}, nil
		}
	})
	a, err := agent.New(agent.Config{Model: model, Tools: []agent.Tool{tool}, FinalVerifier: s})
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.Run(context.Background(), agent.Request{Prompt: "verify"})
	if !errors.Is(err, agent.ErrVerificationFailed) || r.Verification == nil || count != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	state = true
	r2, err := s.Verify(context.Background())
	if err != nil || !r2.Passed() {
		t.Fatal(r2, err)
	}
}
