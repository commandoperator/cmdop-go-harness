// Package verify runs explicitly configured, named checks and exposes their
// structured results to the caller and optionally to an agent. It is not a
// process sandbox and never discovers or executes project commands implicitly.
package verify

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	agent "github.com/commandoperator/cmdop-go-harness"
)

const (
	maxChecks           = 16
	defaultCheckTimeout = 30 * time.Second
	defaultSuiteTimeout = 2 * time.Minute
	maxCheckTimeout     = 5 * time.Minute
	maxSuiteTimeout     = 10 * time.Minute
)

var ErrConfig = errors.New("verify: invalid check or suite configuration")

// Outcome describes a completed check. A false Passed value with no error
// means an observed negative result, not an execution error.
type Outcome struct {
	Passed   bool
	ExitCode *int
}

// CheckFunc is caller-provided trusted code, required to honor ctx. It may
// run an existing test framework or an isolated execution service. A context
// deadline is cooperative; the suite does not abandon a running callback.
type CheckFunc func(context.Context) (Outcome, error)

type Check struct {
	Name    string
	Timeout time.Duration
	Run     CheckFunc
}

type Config struct {
	Checks []Check
	// Timeout includes waiting for another invocation of this suite.
	Timeout time.Duration
}

// Suite serializes its own invocations. Other suites, workspace handles,
// external processes and unrelated callers are not locked by it.
type Suite struct {
	checks  []Check
	timeout time.Duration
	slot    chan struct{}
}

var _ agent.Verifier = (*Suite)(nil)
var namePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func New(cfg Config) (*Suite, error) {
	if len(cfg.Checks) == 0 || len(cfg.Checks) > maxChecks || cfg.Timeout < 0 || cfg.Timeout > maxSuiteTimeout {
		return nil, ErrConfig
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = defaultSuiteTimeout
	}
	checks := append([]Check(nil), cfg.Checks...)
	seen := map[string]bool{}
	for i, c := range checks {
		if !namePattern.MatchString(c.Name) || seen[c.Name] || c.Run == nil || c.Timeout < 0 || c.Timeout > maxCheckTimeout {
			return nil, ErrConfig
		}
		seen[c.Name] = true
		if c.Timeout == 0 {
			checks[i].Timeout = defaultCheckTimeout
		}
	}
	return &Suite{checks: checks, timeout: cfg.Timeout, slot: make(chan struct{}, 1)}, nil
}

func (s *Suite) Verify(ctx context.Context) (agent.VerificationReport, error) {
	if s == nil || s.slot == nil {
		return agent.VerificationReport{}, ErrConfig
	}
	report := agent.VerificationReport{Checks: make([]agent.CheckResult, len(s.checks))}
	for i, c := range s.checks {
		report.Checks[i] = agent.CheckResult{Name: c.Name, Status: agent.CheckNotRun}
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	select {
	case <-ctx.Done():
		return report, ctx.Err()
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	}
	for i, c := range s.checks {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		report.Checks[i] = runCheck(ctx, c)
	}
	return report, ctx.Err()
}

func runCheck(ctx context.Context, c Check) agent.CheckResult {
	step, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	started := time.Now()
	out, err := c.Run(step)
	r := agent.CheckResult{Name: c.Name, DurationMillis: time.Since(started).Milliseconds()}
	switch {
	case errors.Is(step.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		r.Status = agent.CheckTimedOut
	case errors.Is(step.Err(), context.Canceled) || errors.Is(err, context.Canceled):
		r.Status = agent.CheckCanceled
	case err != nil:
		r.Status = agent.CheckError
	case out.ExitCode != nil && ((*out.ExitCode == 0) != out.Passed || *out.ExitCode < 0):
		r.Status = agent.CheckError
	default:
		if out.Passed {
			r.Status = agent.CheckPassed
		} else {
			r.Status = agent.CheckFailed
		}
		if out.ExitCode != nil {
			v := *out.ExitCode
			r.ExitCode = &v
		}
	}
	return r
}

// ToolResult makes an interrupted suite distinguishable from all checks
// passing, even if cancellation occurs just after the last callback.
type ToolResult struct {
	Report   agent.VerificationReport `json:"report"`
	Complete bool                     `json:"complete"`
	Passed   bool                     `json:"passed"`
}

// Tool exposes only the entire preconfigured suite, with no model-selected
// executable, directory, environment or arguments. Failed checks are normal
// structured results, allowing the model to choose a correction. Raw backend
// errors are never exposed. A tool call does not replace a configured final gate.
func (s *Suite) Tool() (agent.Tool, error) {
	if s == nil || s.slot == nil {
		return agent.Tool{}, ErrConfig
	}
	return agent.NewTool(agent.ToolSpec{
		Name:        "verify_project",
		Description: "Run the caller-approved verification checks. Inspect the report; only passed=true means verification succeeded.",
		InputSchema: json.RawMessage("{\"type\":\"object\",\"additionalProperties\":false}"),
	}, func(ctx context.Context, _ struct{}) (ToolResult, error) {
		report, err := s.Verify(ctx)
		// A suite deadline or cancellation is represented by check statuses
		// and unexecuted checks. The core also observes parent cancellation.
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			return ToolResult{}, &agent.ToolFailure{Message: "verification unavailable"}
		}
		return ToolResult{Report: report, Complete: err == nil, Passed: err == nil && report.Passed()}, nil
	})
}
