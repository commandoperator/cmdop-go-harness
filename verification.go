package agent

import (
	"context"
	"errors"
	"regexp"
)

var (
	ErrVerificationFailed      = errors.New("agent: final verification did not pass")
	ErrVerificationUnavailable = errors.New("agent: final verification unavailable")
	ErrInvalidVerification     = errors.New("agent: invalid verification evidence")
)

// CheckStatus distinguishes an observed failure from a check that could not run.
type CheckStatus string

const (
	CheckPassed   CheckStatus = "passed"
	CheckFailed   CheckStatus = "failed"
	CheckError    CheckStatus = "error"
	CheckTimedOut CheckStatus = "timed_out"
	CheckCanceled CheckStatus = "canceled"
	CheckNotRun   CheckStatus = "not_run"
)

// CheckResult is bounded, structured evidence. It deliberately carries no
// command line, raw output, arbitrary error text or sensitive environment.
type CheckResult struct {
	Name           string      `json:"name"`
	Status         CheckStatus `json:"status"`
	DurationMillis int64       `json:"duration_ms"`
	ExitCode       *int        `json:"exit_code,omitempty"`
}

type VerificationReport struct {
	Checks []CheckResult `json:"checks"`
}

var checkName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Passed reports true only for nonempty, valid, entirely successful evidence.
func (r VerificationReport) Passed() bool {
	if !validVerification(r) {
		return false
	}
	for _, c := range r.Checks {
		if c.Status != CheckPassed {
			return false
		}
	}
	return true
}
func validVerification(r VerificationReport) bool {
	if len(r.Checks) == 0 || len(r.Checks) > 16 {
		return false
	}
	seen := map[string]bool{}
	for _, c := range r.Checks {
		if !checkName.MatchString(c.Name) || seen[c.Name] || c.DurationMillis < 0 {
			return false
		}
		seen[c.Name] = true
		switch c.Status {
		case CheckPassed:
			if c.ExitCode != nil && *c.ExitCode != 0 {
				return false
			}
		case CheckFailed:
			if c.ExitCode != nil && *c.ExitCode <= 0 {
				return false
			}
		case CheckError, CheckTimedOut, CheckCanceled, CheckNotRun:
			if c.ExitCode != nil {
				return false
			}
		default:
			return false
		}
		if c.Status == CheckNotRun && c.DurationMillis != 0 {
			return false
		}
	}
	return true
}
func cloneVerification(r VerificationReport) *VerificationReport {
	copyReport := VerificationReport{Checks: append([]CheckResult(nil), r.Checks...)}
	for i := range copyReport.Checks {
		if p := copyReport.Checks[i].ExitCode; p != nil {
			v := *p
			copyReport.Checks[i].ExitCode = &v
		}
	}
	return &copyReport
}

// Verifier is an explicitly trusted caller capability. Verify must return
// bounded evidence and honor cancellation; it may perform effects. A report
// is an observation at check time, not a proof of immutability or correctness.
type Verifier interface {
	Verify(context.Context) (VerificationReport, error)
}
