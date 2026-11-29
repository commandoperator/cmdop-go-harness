// Package subagents provides explicit, synchronous child-agent delegation.
// It never discovers agents, transfers control or starts background work.
package subagents

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	agent "github.com/commandoperator/cmdop-go-harness"
)

const (
	maxChildren       = 16
	maxNameBytes      = 64
	maxDescription    = 256
	maxTaskBytes      = 8 << 10
	maxInstruction    = 8 << 10
	maxOutputBytes    = 16 << 10
	maxEncodedOutput  = 60 << 10
	maxRuns           = 16
	maxChildSteps     = 16
	maxChildToolCalls = 32
	maxTotalSteps     = maxRuns * maxChildSteps
	maxTotalToolCalls = maxRuns * maxChildToolCalls
)

var (
	ErrConfig      = errors.New("subagents: invalid configuration")
	ErrUnknown     = errors.New("subagents: unknown child")
	ErrTask        = errors.New("subagents: invalid task")
	ErrBudget      = errors.New("subagents: delegation budget exhausted")
	ErrBusy        = errors.New("subagents: a child is already active")
	ErrNested      = errors.New("subagents: nested delegation is not enabled")
	ErrChildFailed = errors.New("subagents: child run failed")
	ErrOutput      = errors.New("subagents: invalid or excessive child output")
	childName      = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
)

// Child is a caller-reviewed definition. Config is independent of the parent
// and must explicitly contain every authorized model, tool and verifier.
// Instructions are trusted application configuration, not discovered data.
type Child struct {
	Name         string
	Description  string
	Instructions string
	Config       agent.Config
}

// Config sets one delegation scope's lifetime limits. Zero selects four
// attempts, 16 reserved model steps, 32 reserved tool calls, and 30 seconds
// per child. Full child limits are charged before execution, even on failure.
// Counts do not represent tokens, money, or resource isolation.
type Config struct {
	Children          []Child
	MaxRuns           int
	MaxTotalSteps     int
	MaxTotalToolCalls int
	Timeout           time.Duration
}

// Result exposes only a successful child's final text and attempt counts.
// The text may be untrusted or sensitive; the caller authorizes its sharing.
type Result struct {
	Child     string `json:"child"`
	Text      string `json:"text"`
	Steps     int    `json:"steps"`
	ToolCalls int    `json:"tool_calls"`
}

// Stats describes lifetime reservations and outcomes, not a billable usage
// estimate. Started = Succeeded + Failed + one if Active.
type Stats struct {
	Started           int
	Succeeded         int
	Failed            int
	ReservedSteps     int
	ReservedToolCalls int
	Active            bool
}

type preparedChild struct {
	name, description, instructions string
	runner                          *agent.Agent
	steps, toolCalls                int
}

// Scope is a one-turn, non-resettable delegation budget with immutable child
// definitions. It is safe for concurrent calls, but permits only one active
// child. Do not copy a Scope. No background work or resources require Close.
type Scope struct {
	children map[string]preparedChild
	names    []string
	timeout  time.Duration
	runs     int
	steps    int
	calls    int

	mu    sync.Mutex
	stats Stats
}

type delegationKey struct{}

func boundedText(s string, max int, required bool) bool {
	return len(s) <= max && utf8.ValidString(s) &&
		(!required || strings.TrimSpace(s) != "") &&
		strings.IndexFunc(s, func(r rune) bool {
			return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
		}) < 0
}

func limit(n, def, max int) (int, bool) {
	if n == 0 {
		n = def
	}
	return n, n > 0 && n <= max
}

// New validates all child configurations before returning a scope. It does
// not invoke models or handlers. Child limits default to four model steps
// and eight tool attempts; hard ceilings are 16 and 32 respectively.
func New(cfg Config) (*Scope, error) {
	if len(cfg.Children) == 0 || len(cfg.Children) > maxChildren {
		return nil, ErrConfig
	}
	runs, okRuns := limit(cfg.MaxRuns, 4, maxRuns)
	steps, okSteps := limit(cfg.MaxTotalSteps, 16, maxTotalSteps)
	calls, okCalls := limit(cfg.MaxTotalToolCalls, 32, maxTotalToolCalls)
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	if !okRuns || !okSteps || !okCalls || cfg.Timeout < 0 || cfg.Timeout > 2*time.Minute {
		return nil, ErrConfig
	}
	s := &Scope{children: make(map[string]preparedChild, len(cfg.Children)),
		timeout: cfg.Timeout, runs: runs, steps: steps, calls: calls}
	for _, ch := range cfg.Children {
		if len(ch.Name) > maxNameBytes || !childName.MatchString(ch.Name) ||
			!boundedText(ch.Description, maxDescription, true) ||
			!boundedText(ch.Instructions, maxInstruction, false) {
			return nil, ErrConfig
		}
		if _, exists := s.children[ch.Name]; exists {
			return nil, ErrConfig
		}
		n, validSteps := limit(ch.Config.MaxSteps, 4, maxChildSteps)
		t, validCalls := limit(ch.Config.MaxToolCalls, 8, maxChildToolCalls)
		if !validSteps || !validCalls || n > steps || t > calls {
			return nil, ErrConfig
		}
		ch.Config.MaxSteps, ch.Config.MaxToolCalls = n, t
		runner, err := agent.New(ch.Config)
		if err != nil {
			return nil, ErrConfig
		}
		s.children[ch.Name] = preparedChild{
			name: ch.Name, description: ch.Description, instructions: ch.Instructions,
			runner: runner, steps: n, toolCalls: t,
		}
		s.names = append(s.names, ch.Name)
	}
	sort.Strings(s.names)
	return s, nil
}

// Stats returns a coherent copy of the scope's current counters.
func (s *Scope) Stats() Stats {
	if s == nil {
		return Stats{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

func (s *Scope) reserve(ctx context.Context, child preparedChild) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.stats.Active {
		return ErrBusy
	}
	if s.stats.Started >= s.runs ||
		child.steps > s.steps-s.stats.ReservedSteps ||
		child.toolCalls > s.calls-s.stats.ReservedToolCalls {
		return ErrBudget
	}
	s.stats.Started++
	s.stats.ReservedSteps += child.steps
	s.stats.ReservedToolCalls += child.toolCalls
	s.stats.Active = true
	return nil
}

func (s *Scope) finish(success bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stats.Active = false
	if success {
		s.stats.Succeeded++
	} else {
		s.stats.Failed++
	}
}

// Run synchronously executes one independent child turn. The caller must
// pass a context and supply cooperating models/tools. Cancellation does not
// roll back effects. Failed runs return no child transcript or raw error.
func (s *Scope) Run(ctx context.Context, name, task string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if ctx.Value(delegationKey{}) != nil {
		return Result{}, ErrNested
	}
	if s == nil || len(s.children) == 0 {
		return Result{}, ErrConfig
	}
	child, ok := s.children[name]
	if !ok {
		return Result{}, ErrUnknown
	}
	if !boundedText(task, maxTaskBytes, true) {
		return Result{}, ErrTask
	}
	if err := s.reserve(ctx, child); err != nil {
		return Result{}, err
	}
	success := false
	defer func() { s.finish(success) }()
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, delegationKey{}, true), s.timeout)
	defer cancel()
	req := agent.Request{Prompt: task}
	if strings.TrimSpace(child.instructions) != "" {
		req.History = []agent.Message{{Role: agent.RoleSystem, Text: child.instructions}}
	}
	result, err := child.runner.Run(ctx, req)
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil {
		return Result{}, ErrChildFailed
	}
	if !boundedText(result.Text, maxOutputBytes, true) {
		return Result{}, ErrOutput
	}
	out := Result{Child: child.name, Text: result.Text, Steps: result.Steps, ToolCalls: result.ToolCalls}
	raw, err := json.Marshal(out)
	if err != nil || len(raw) > maxEncodedOutput {
		return Result{}, ErrOutput
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	success = true
	return out, nil
}

type delegationInput struct {
	Child string `json:"child"`
	Task  string `json:"task"`
}

// Tool creates a caller-registerable delegate tool tied to this scope.
// Register only on the intended parent for one turn. Names are a fixed
// enum, not a model-controlled registry. The parent gets only Result;
// errors follow the core's ordinary redaction policy.
func (s *Scope) Tool() (agent.Tool, error) {
	if s == nil || len(s.names) == 0 {
		return agent.Tool{}, ErrConfig
	}
	desc := strings.Builder{}
	desc.WriteString("Delegate a specific task to one approved child agent. The child receives only the task, not this conversation. Available children:")
	for _, name := range s.names {
		desc.WriteString("\n")
		desc.WriteString(name)
		desc.WriteString(": ")
		desc.WriteString(s.children[name].description)
	}
	schema, err := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"child": map[string]any{"type": "string", "enum": s.names},
			"task":  map[string]any{"type": "string", "minLength": 1, "maxLength": maxTaskBytes},
		},
		"required": []string{"child", "task"}, "additionalProperties": false,
	})
	if err != nil {
		return agent.Tool{}, ErrConfig
	}
	return agent.NewTool(agent.ToolSpec{Name: "delegate", Description: desc.String(), InputSchema: schema},
		func(ctx context.Context, in delegationInput) (Result, error) {
			return s.Run(ctx, in.Child, in.Task)
		})
}
