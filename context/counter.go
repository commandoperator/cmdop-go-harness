// Package contextbudget provides explicit, local history budgeting helpers.
// It never changes the agent loop or calls a provider on its own.
package contextbudget

import (
	"context"
	"errors"
	"unicode/utf8"

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/tiktoken-go/tokenizer"
)

var (
	ErrConfig   = errors.New("context budget: invalid configuration")
	ErrLimit    = errors.New("context budget: resource limit exceeded")
	ErrEstimate = errors.New("context budget: counting or estimation failed")
	ErrBudget   = errors.New("context budget: required history does not fit")
	ErrNative   = errors.New("context budget: native history selection unsupported")
)

const maxTextBytes = 64 << 10
const maxTokens = 1 << 30

type Encoding string

const (
	Cl100kBase Encoding = "cl100k_base"
	O200kBase  Encoding = "o200k_base"
)

// Counter counts ordinary text using an explicit embedded vocabulary. It
// does not infer model names, fetch dictionaries or encode special tokens.
type Counter struct{ codec tokenizer.Codec }

func NewCounter(enc Encoding) (*Counter, error) {
	if enc != Cl100kBase && enc != O200kBase {
		return nil, ErrConfig
	}
	c, err := tokenizer.Get(tokenizer.Encoding(enc))
	if err != nil {
		return nil, ErrEstimate
	}
	c.SetErrorMode(tokenizer.ErrorModeStrict)
	return &Counter{codec: c}, nil
}

// Count reports text tokens, not the complete provider request cost. Inputs
// must be valid UTF-8 and at most 64 KiB. Counting is synchronous; cancellation
// is checked before and after it, not a hard CPU deadline.
func (c *Counter) Count(ctx context.Context, text string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if c == nil || c.codec == nil {
		return 0, ErrConfig
	}
	if len(text) > maxTextBytes {
		return 0, ErrLimit
	}
	if !utf8.ValidString(text) {
		return 0, ErrEstimate
	}
	n, err := c.codec.Count(text)
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if err != nil || n < 0 || n > len(text) {
		return 0, ErrEstimate
	}
	return n, nil
}

// EstimateFunc estimates the additive cost of one complete message. A caller
// implementation must honor context and return a nonnegative bounded cost.
// Select supplies a copy, and does not expose arbitrary estimator errors.
type EstimateFunc func(context.Context, agent.Message) (int, error)

// Estimator constructs a text-based estimate with caller-supplied framing
// overhead. The estimate sums field token counts and overhead; it is not an
// exact provider wire count. Reserve space for prompt, tools and output.
func (c *Counter) Estimator(perMessage, perToolCall int) (EstimateFunc, error) {
	if c == nil || c.codec == nil || perMessage < 0 || perMessage > maxTokens || perToolCall < 0 || perToolCall > maxTokens {
		return nil, ErrConfig
	}
	return func(ctx context.Context, m agent.Message) (int, error) {
		if m.Native != nil {
			return 0, ErrNative
		}
		total := perMessage
		add := func(s string) error {
			n, err := c.Count(ctx, s)
			if err != nil {
				return err
			}
			if n > maxTokens-total {
				return ErrLimit
			}
			total += n
			return nil
		}
		for _, s := range []string{string(m.Role), m.Text, m.ToolCallID} {
			if err := add(s); err != nil {
				return 0, err
			}
		}
		if m.ToolError {
			if err := add("true"); err != nil {
				return 0, err
			}
		}
		for _, call := range m.ToolCalls {
			if perToolCall > maxTokens-total {
				return 0, ErrLimit
			}
			total += perToolCall
			for _, s := range []string{call.ID, call.Name, call.Arguments} {
				if err := add(s); err != nil {
					return 0, err
				}
			}
		}
		return total, nil
	}, nil
}
