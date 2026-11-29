package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type nativeModel struct {
	modelFunc
	format string
}

func (m nativeModel) NativeHistoryFormat() string { return m.format }

func TestNativeHistoryOwnershipAndContinuation(t *testing.T) {
	state := &NativeHistory{Format: "fixture.native", Data: json.RawMessage(`{"opaque":"fixture"}`)}
	step := 0
	model := nativeModel{format: state.Format, modelFunc: func(_ context.Context, req ModelRequest, _ func(string) error) (ModelResponse, error) {
		step++
		if step == 1 {
			return ModelResponse{Text: "one", Native: state}, nil
		}
		if req.Messages[1].Native == nil || string(req.Messages[1].Native.Data) != `{"opaque":"fixture"}` {
			t.Fatal("history lost")
		}
		req.Messages[1].Native.Data[0] = '!'
		req.Messages[1].Native.Format = "changed"
		return ModelResponse{Text: "two"}, nil
	}}
	a := newAgent(t, Config{Model: model})
	first, err := a.Run(context.Background(), Request{Prompt: "one"})
	if err != nil {
		t.Fatal(err)
	}
	state.Data[0] = '!'
	state.Format = "changed"
	second, err := a.Run(context.Background(), Request{Prompt: "two", History: first.Messages})
	if err != nil || second.Text != "two" {
		t.Fatal(err)
	}
	if string(first.Messages[1].Native.Data) != `{"opaque":"fixture"}` || first.Messages[1].Native.Format != "fixture.native" {
		t.Fatal("caller history mutated")
	}
}

func TestNativeHistoryRejectedBeforeModelOrTool(t *testing.T) {
	const format = "fixture.native"
	valid := &NativeHistory{Format: format, Data: json.RawMessage("{}")}
	for _, tc := range []struct {
		format  string
		history []Message
	}{
		{"", []Message{{Role: RoleUser, Text: "x"}, {Role: RoleAssistant, Text: "y", Native: valid}}},
		{"other", []Message{{Role: RoleUser, Text: "x"}, {Role: RoleAssistant, Text: "y", Native: valid}}},
		{format, []Message{{Role: RoleUser, Text: "x", Native: valid}, {Role: RoleAssistant, Text: "y"}}},
		{format, []Message{{Role: RoleUser, Text: "x"}, {Role: RoleAssistant, Text: "y", Native: &NativeHistory{Format: format, Data: json.RawMessage("null")}}}},
	} {
		a := newAgent(t, Config{Model: nativeModel{format: tc.format, modelFunc: func(context.Context, ModelRequest, func(string) error) (ModelResponse, error) {
			t.Fatal("model called")
			return ModelResponse{}, nil
		}}})
		if _, err := a.Run(context.Background(), Request{Prompt: "next", History: tc.history}); !errors.Is(err, ErrInvalidHistory) {
			t.Fatal(err)
		}
	}
	called := false
	tool := addTool(t, func(context.Context, addInput) (int, error) { called = true; return 0, nil })
	for _, n := range []*NativeHistory{
		{Format: "other", Data: json.RawMessage("{}")},
		{Format: format, Data: json.RawMessage("{")},
		{Format: format, Data: json.RawMessage("{\"x\":\"" + strings.Repeat("x", maxNativeBytes) + "\"}")},
	} {
		a := newAgent(t, Config{Tools: []Tool{tool}, Model: nativeModel{format: format, modelFunc: func(context.Context, ModelRequest, func(string) error) (ModelResponse, error) {
			r := toolCall("call", "add", "{\"a\":1,\"b\":2}")
			r.Native = n
			return r, nil
		}}})
		if _, err := a.Run(context.Background(), Request{Prompt: "test"}); !errors.Is(err, ErrInvalidResponse) || called {
			t.Fatalf("err=%v tool=%t", err, called)
		}
	}
}

func TestNativeHistoryTotalLimit(t *testing.T) {
	raw := json.RawMessage("{\"x\":\"" + strings.Repeat("x", maxNativeBytes-8) + "\"}")
	var messages []Message
	for i := 0; i < 9; i++ {
		messages = append(messages, Message{Role: RoleAssistant, Native: &NativeHistory{Format: "fixture", Data: raw}})
	}
	if _, err := historyNativeBytes(messages, "fixture"); !errors.Is(err, ErrInvalidHistory) {
		t.Fatal(err)
	}
}
