package contextbudget

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	agent "github.com/commandoperator/cmdop-go-harness"
)

func one(_ context.Context, _ agent.Message) (int, error) { return 1, nil }
func sample() []agent.Message {
	return []agent.Message{
		{Role: agent.RoleSystem, Text: "system"},
		{Role: agent.RoleUser, Text: "first"},
		{Role: agent.RoleAssistant, Text: "answer"},
		{Role: agent.RoleUser, Text: "second"},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "id-1", Name: "read", Arguments: "{}"}, {ID: "id-2", Name: "read", Arguments: "{}"}}},
		{Role: agent.RoleTool, ToolCallID: "id-1", Text: "first result"},
		{Role: agent.RoleTool, ToolCallID: "id-2", Text: "second result"},
		{Role: agent.RoleAssistant, Text: "answer"},
		{Role: agent.RoleUser, Text: "last"},
		{Role: agent.RoleAssistant, Text: "last answer"},
	}
}
func TestSelectCompleteTurns(t *testing.T) {
	ctx := context.Background()
	h := sample()
	got, err := Select(ctx, h, Budget{MaxTokens: 10, ReserveTokens: 2}, one)
	if err != nil {
		t.Fatal(err)
	}
	// system + two newest turns (five messages and two messages).
	want := append([]agent.Message{h[0]}, h[3:]...)
	if !reflect.DeepEqual(got.Messages, want) || got.KeptTurns != 2 || got.DroppedTurns != 1 || got.EstimatedHistoryTokens != 8 || got.ReservedTokens != 2 {
		t.Fatalf("%+v", got)
	}
	if err = agent.ValidateHistory(got.Messages, ""); err != nil {
		t.Fatal(err)
	}
	got.Messages[2].ToolCalls[0].Name = "changed"
	if h[4].ToolCalls[0].Name != "read" {
		t.Fatal("aliased input")
	}
	got, err = Select(ctx, h, Budget{MaxTokens: 7, ReserveTokens: 2}, one)
	if err != nil || got.KeptTurns != 1 || got.DroppedTurns != 2 || len(got.Messages) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	_, err = Select(ctx, h, Budget{MaxTokens: 5, MinimumTurns: 2}, one)
	if !errors.Is(err, ErrBudget) {
		t.Fatal(err)
	}
	_, err = Select(ctx, h, Budget{MaxTokens: 2}, one)
	if !errors.Is(err, ErrBudget) {
		t.Fatal(err)
	}
}
func TestSelectionStopsAtFirstNonFittingTurn(t *testing.T) {
	h := sample()
	visitedOld := false
	out, err := Select(context.Background(), h, Budget{MaxTokens: 5}, func(_ context.Context, m agent.Message) (int, error) {
		if m.Text == "first" {
			visitedOld = true
		}
		if len(m.ToolCalls) > 0 {
			m.ToolCalls[0].Name = "bad"
			return 100, nil
		}
		return 1, nil
	})
	if err != nil || out.KeptTurns != 1 || visitedOld || h[4].ToolCalls[0].Name != "read" {
		t.Fatalf("%+v %v", out, err)
	}
}
func TestSelectValidationAndErrors(t *testing.T) {
	ctx := context.Background()
	h := sample()
	for _, b := range []Budget{{}, {MaxTokens: 1, ReserveTokens: 2}, {MaxTokens: 3, MinimumTurns: -1}, {MaxTokens: maxTokens + 1}} {
		if _, err := Select(ctx, h, b, one); !errors.Is(err, ErrConfig) {
			t.Fatal(err)
		}
	}
	for _, bad := range [][]agent.Message{h[:5], h[1:2], append(append([]agent.Message{}, h...), agent.Message{Role: agent.RoleUser, Text: "unfinished"})} {
		if _, err := Select(ctx, bad, Budget{MaxTokens: 100}, one); !errors.Is(err, agent.ErrInvalidHistory) {
			t.Fatal(err)
		}
	}
	native := sample()
	native[4].Native = &agent.NativeHistory{Format: "fixture", Data: json.RawMessage("{}")}
	if _, err := Select(ctx, native, Budget{MaxTokens: 100}, one); !errors.Is(err, ErrNative) {
		t.Fatal(err)
	}
	if _, err := Select(ctx, make([]agent.Message, maxMessages+1), Budget{MaxTokens: 100}, one); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	h = sample()
	h[0].Text = strings.Repeat("x", maxHistoryBytes+1)
	if _, err := Select(ctx, h, Budget{MaxTokens: 100}, one); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	h = sample()
	if _, err := Select(ctx, h, Budget{MaxTokens: 100}, func(context.Context, agent.Message) (int, error) { return -1, nil }); !errors.Is(err, ErrEstimate) {
		t.Fatal(err)
	}
	if _, err := Select(ctx, h, Budget{MaxTokens: 100}, func(context.Context, agent.Message) (int, error) { return 0, errors.New("private") }); !errors.Is(err, ErrEstimate) || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(ctx)
	_, err := Select(c, h, Budget{MaxTokens: 100}, func(context.Context, agent.Message) (int, error) { cancel(); return 1, nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	out, err := Select(ctx, nil, Budget{MaxTokens: 10, ReserveTokens: 10}, one)
	if err != nil || len(out.Messages) != 0 || out.KeptTurns != 0 {
		t.Fatal(out, err)
	}
	out, err = Select(ctx, h[:1], Budget{MaxTokens: 10}, one)
	if err != nil || len(out.Messages) != 1 || out.KeptTurns != 0 {
		t.Fatal(out, err)
	}
}
func TestCounterAndEstimate(t *testing.T) {
	ctx := context.Background()
	if _, err := NewCounter("unknown"); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
	var empty Counter
	if _, err := empty.Count(ctx, "hi"); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
	for _, enc := range []Encoding{Cl100kBase, O200kBase} {
		c, err := NewCounter(enc)
		if err != nil {
			t.Fatal(err)
		}
		n, err := c.Count(ctx, "2 + 2 = 4")
		if err != nil || n != 7 {
			t.Fatal(n, err)
		}
		if _, err = c.Count(ctx, string([]byte{0xff})); !errors.Is(err, ErrEstimate) {
			t.Fatal(err)
		}
		if _, err = c.Count(ctx, strings.Repeat("x", maxTextBytes+1)); !errors.Is(err, ErrLimit) {
			t.Fatal(err)
		}
		if _, err = c.Estimator(-1, 0); !errors.Is(err, ErrConfig) {
			t.Fatal(err)
		}
		e, err := c.Estimator(3, 5)
		if err != nil {
			t.Fatal(err)
		}
		m := sample()[4]
		m.ToolError = true
		n, err = e(ctx, m)
		if err != nil || n <= 13 {
			t.Fatal(n, err)
		}
		m.Native = &agent.NativeHistory{Format: "fixture", Data: json.RawMessage("{}")}
		if _, err = e(ctx, m); !errors.Is(err, ErrNative) {
			t.Fatal(err)
		}
		out, err := Select(ctx, sample(), Budget{MaxTokens: 1000, ReserveTokens: 10}, e)
		if err != nil || out.KeptTurns != 3 || out.EstimatedHistoryTokens <= 0 {
			t.Fatal(out, err)
		}
		var wg sync.WaitGroup
		for range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				n, err := c.Count(ctx, "2 + 2 = 4")
				if err != nil || n != 7 {
					t.Error(n, err)
				}
			}()
		}
		wg.Wait()
	}
}
