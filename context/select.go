package contextbudget

import (
	"context"
	"errors"
	"unicode/utf8"

	agent "github.com/commandoperator/cmdop-go-harness"
)

const (
	maxHistoryBytes = 16 << 20
	maxMessages     = 2048
	maxCalls        = 4096
)

// Budget is an explicit estimated total capacity. ReserveTokens is budgeted
// for the new prompt, tool schemas, output and provider framing not already
// counted. MinimumTurns defaults to one, clamped to the available turns.
type Budget struct {
	MaxTokens     int
	ReserveTokens int
	MinimumTurns  int
}

type Selection struct {
	Messages               []agent.Message
	KeptTurns              int
	DroppedTurns           int
	EstimatedHistoryTokens int
	ReservedTokens         int
}

func copyMessage(m agent.Message) agent.Message {
	if m.ToolCalls != nil {
		m.ToolCalls = append([]agent.ToolCall{}, m.ToolCalls...)
	}
	return m
}

func historyStarts(ctx context.Context, history []agent.Message) ([]int, error) {
	if len(history) > maxMessages {
		return nil, ErrLimit
	}
	bytes, calls := 0, 0
	add := func(s string) bool {
		if len(s) > maxHistoryBytes-bytes || !utf8.ValidString(s) {
			return false
		}
		bytes += len(s)
		return true
	}
	var starts []int
	for i, m := range history {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if m.Native != nil {
			return nil, ErrNative
		}
		if !add(string(m.Role)) || !add(m.Text) || !add(m.ToolCallID) {
			return nil, ErrLimit
		}
		if len(m.ToolCalls) > maxCalls-calls {
			return nil, ErrLimit
		}
		calls += len(m.ToolCalls)
		for _, call := range m.ToolCalls {
			if !add(call.ID) || !add(call.Name) || !add(call.Arguments) {
				return nil, ErrLimit
			}
		}
		if m.Role == agent.RoleUser {
			starts = append(starts, i)
		}
	}
	if err := agent.ValidateHistory(history, ""); err != nil {
		return nil, agent.ErrInvalidHistory
	}
	return starts, nil
}

// Select retains the optional system message and the longest recent contiguous
// suffix of complete user turns that fits the supplied additive estimate.
// It validates the whole original history, never splits a tool group and
// never runs a model or a tool. It rejects native history in this version.
func Select(ctx context.Context, history []agent.Message, b Budget, estimate EstimateFunc) (Selection, error) {
	if err := ctx.Err(); err != nil {
		return Selection{}, err
	}
	if b.MaxTokens <= 0 || b.MaxTokens > maxTokens || b.ReserveTokens < 0 || b.ReserveTokens > b.MaxTokens ||
		b.MinimumTurns < 0 || b.MinimumTurns > maxMessages || estimate == nil {
		return Selection{}, ErrConfig
	}
	starts, err := historyStarts(ctx, history)
	if err != nil {
		return Selection{}, err
	}
	remaining := b.MaxTokens - b.ReserveTokens
	out := Selection{Messages: []agent.Message{}, ReservedTokens: b.ReserveTokens}
	count := func(m agent.Message) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n, err := estimate(ctx, copyMessage(m))
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if errors.Is(err, ErrLimit) {
			return 0, ErrLimit
		}
		if err != nil || n < 0 || n > maxTokens {
			return 0, ErrEstimate
		}
		return n, nil
	}
	if len(history) > 0 && history[0].Role == agent.RoleSystem {
		n, err := count(history[0])
		if err != nil {
			return Selection{}, err
		}
		if n > remaining {
			return Selection{}, ErrBudget
		}
		remaining -= n
		out.Messages = append(out.Messages, copyMessage(history[0]))
	}
	start := len(history)
	for i := len(starts) - 1; i >= 0; i-- {
		cost := 0
		fits := true
		for j := starts[i]; j < start; j++ {
			n, err := count(history[j])
			if err != nil {
				return Selection{}, err
			}
			if n > remaining-cost {
				fits = false
				break
			}
			cost += n
		}
		if !fits {
			break
		}
		remaining -= cost
		out.KeptTurns++
		start = starts[i]
	}
	if out.KeptTurns < min(len(starts), max(1, b.MinimumTurns)) {
		return Selection{}, ErrBudget
	}
	out.DroppedTurns = len(starts) - out.KeptTurns
	for _, m := range history[start:] {
		out.Messages = append(out.Messages, copyMessage(m))
	}
	out.EstimatedHistoryTokens = b.MaxTokens - b.ReserveTokens - remaining
	if err := ctx.Err(); err != nil {
		return Selection{}, err
	}
	return out, nil
}
