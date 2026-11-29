package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type verifierFunc func(context.Context) (VerificationReport, error)

func (f verifierFunc) Verify(ctx context.Context) (VerificationReport, error) { return f(ctx) }

func TestFinalVerifierRunsAfterTools(t *testing.T) {
	var effects, verifications, models int
	tool := addTool(t, func(context.Context, addInput) (int, error) { effects++; return 5, nil })
	code := 0
	report := VerificationReport{Checks: []CheckResult{{Name: "tests", Status: CheckPassed, ExitCode: &code}}}
	model := modelFunc(func(_ context.Context, req ModelRequest, _ func(string) error) (ModelResponse, error) {
		models++
		if models == 1 {
			return toolCall("1", "add", "{\"a\":2,\"b\":3}"), nil
		}
		if effects != 1 || verifications != 0 {
			t.Fatal("wrong final gate order")
		}
		return ModelResponse{Text: "done"}, nil
	})
	a := newAgent(t, Config{Model: model, Tools: []Tool{tool}, FinalVerifier: verifierFunc(func(context.Context) (VerificationReport, error) {
		verifications++
		if effects != 1 || models != 2 {
			t.Fatal("wrong execution order")
		}
		return report, nil
	})})
	r, err := a.Run(context.Background(), Request{Prompt: "work"})
	if err != nil || r.Text != "done" || r.Verification == nil || !r.Verification.Passed() || verifications != 1 || models != 2 || effects != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	report.Checks[0].Status = CheckFailed
	code = 9
	if !r.Verification.Passed() || *r.Verification.Checks[0].ExitCode != 0 {
		t.Fatal("report aliased")
	}
}

func TestFinalVerifierFailureIsNotSuccess(t *testing.T) {
	negative := -1
	zero := 0
	for _, tc := range []struct {
		name     string
		report   VerificationReport
		backend  error
		want     error
		retained bool
	}{
		{"failed", VerificationReport{Checks: []CheckResult{{Name: "lint", Status: CheckFailed}}}, nil, ErrVerificationFailed, true},
		{"timeout", VerificationReport{Checks: []CheckResult{{Name: "lint", Status: CheckTimedOut}}}, nil, ErrVerificationFailed, true},
		{"not-run", VerificationReport{Checks: []CheckResult{{Name: "lint", Status: CheckNotRun}}}, nil, ErrVerificationFailed, true},
		{"unavailable", VerificationReport{Checks: []CheckResult{{Name: "lint", Status: CheckError}}}, errors.New("private-backend-detail"), ErrVerificationUnavailable, true},
		{"empty", VerificationReport{}, nil, ErrInvalidVerification, false},
		{"duplicate", VerificationReport{Checks: []CheckResult{{Name: "lint", Status: CheckPassed}, {Name: "lint", Status: CheckPassed}}}, nil, ErrInvalidVerification, false},
		{"unknown", VerificationReport{Checks: []CheckResult{{Name: "lint", Status: "maybe"}}}, nil, ErrInvalidVerification, false},
		{"negative-exit", VerificationReport{Checks: []CheckResult{{Name: "lint", Status: CheckFailed, ExitCode: &negative}}}, nil, ErrInvalidVerification, false},
		{"failed-zero", VerificationReport{Checks: []CheckResult{{Name: "lint", Status: CheckFailed, ExitCode: &zero}}}, nil, ErrInvalidVerification, false},
		{"not-run-duration", VerificationReport{Checks: []CheckResult{{Name: "lint", Status: CheckNotRun, DurationMillis: 1}}}, nil, ErrInvalidVerification, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			a := newAgent(t, Config{Model: modelFunc(func(context.Context, ModelRequest, func(string) error) (ModelResponse, error) {
				return ModelResponse{Text: "claimed done"}, nil
			}), FinalVerifier: verifierFunc(func(context.Context) (VerificationReport, error) { calls++; return tc.report, tc.backend })})
			r, err := a.Run(context.Background(), Request{Prompt: "check"})
			if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private-backend-detail") || calls != 1 || r.Text != "claimed done" || r.Steps != 1 || len(r.Messages) != 2 || (r.Verification != nil) != tc.retained {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}

func TestFinalVerifierCancellationAndNoEarlyExecution(t *testing.T) {
	model := modelFunc(func(context.Context, ModelRequest, func(string) error) (ModelResponse, error) {
		return ModelResponse{Text: "done"}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newAgent(t, Config{Model: model, FinalVerifier: verifierFunc(func(context.Context) (VerificationReport, error) {
		cancel()
		return VerificationReport{Checks: []CheckResult{{Name: "test", Status: CheckCanceled}}}, context.Canceled
	})})
	r, err := a.Run(ctx, Request{Prompt: "work"})
	if !errors.Is(err, context.Canceled) || r.Verification == nil {
		t.Fatalf("%+v %v", r, err)
	}
	a = newAgent(t, Config{Model: modelFunc(func(context.Context, ModelRequest, func(string) error) (ModelResponse, error) {
		return ModelResponse{}, errors.New("model error")
	}), FinalVerifier: verifierFunc(func(context.Context) (VerificationReport, error) {
		t.Fatal("verifier called after model failure")
		return VerificationReport{}, nil
	})})
	r, err = a.Run(context.Background(), Request{Prompt: "work"})
	if err == nil || r.Verification != nil {
		t.Fatalf("%+v %v", r, err)
	}
	var missing verifierFunc
	if _, err := New(Config{Model: model, FinalVerifier: missing}); err == nil {
		t.Fatal("typed nil verifier accepted")
	}
	a = newAgent(t, Config{Model: model})
	r, err = a.Run(context.Background(), Request{Prompt: "work"})
	if err != nil || r.Verification != nil {
		t.Fatalf("%+v %v", r, err)
	}
}
