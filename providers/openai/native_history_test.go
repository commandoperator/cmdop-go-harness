package openai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	agent "github.com/commandoperator/cmdop-go-harness"
)

func reasoningEvents(index int, id string) ([]fixtureEvent, map[string]any) {
	initial := map[string]any{"type": "reasoning", "id": id, "summary": []any{}, "encrypted_content": "partial-fixture"}
	final := map[string]any{"type": "reasoning", "id": id, "summary": []any{}, "encrypted_content": "opaque-fixture-final"}
	return []fixtureEvent{
		{"type": "response.output_item.added", "output_index": index, "item": initial},
		{"type": "response.output_item.done", "output_index": index, "item": final},
	}, final
}

func nativeFixture() []fixtureEvent {
	events := []fixtureEvent{created()}
	rs, reason := reasoningEvents(0, "rs_1")
	txt, msg := textEvents(1, "msg_1", "Checking. ")
	txt[0]["item"].(map[string]any)["phase"] = "commentary"
	msg["phase"] = "commentary"
	call, fc := callEvents(2, "fc_1", "call_1", "add", "{\"a\":2}")
	events = append(events, rs...)
	events = append(events, txt...)
	events = append(events, call...)
	return append(events, complete(reason, msg, fc))
}

func TestNativeResponsesRoundTrip(t *testing.T) {
	type args struct {
		A int `json:"a"`
	}
	var toolCalls, requests atomic.Int32
	tool, err := agent.NewTool(agent.ToolSpec{Name: "add", Description: "Add one", InputSchema: json.RawMessage("{\"type\":\"object\",\"properties\":{\"a\":{\"type\":\"integer\"}},\"required\":[\"a\"]}")}, func(_ context.Context, in args) (int, error) { toolCalls.Add(1); return in.A + 1, nil })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		var q struct {
			Input   []json.RawMessage `json:"input"`
			Include []string          `json:"include"`
			Store   *bool             `json:"store"`
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			http.Error(w, "bad", 400)
			return
		}
		if q.Store == nil || *q.Store || len(q.Include) != 1 || q.Include[0] != "reasoning.encrypted_content" {
			t.Error("native request options")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			if len(q.Input) != 1 {
				t.Error("unexpected initial history")
			}
			responseSSE(w, nativeFixture())
		case 2, 3:
			wantCount := 5
			if n == 3 {
				wantCount = 7
			}
			if len(q.Input) != wantCount {
				t.Errorf("input item count %d want %d", len(q.Input), wantCount)
				return
			}
			original := nativeFixture()
			final := original[len(original)-1]["response"].(map[string]any)["output"].([]any)
			for i, v := range final {
				b, _ := json.Marshal(v)
				if !sameJSON(b, q.Input[i+1]) {
					t.Errorf("native output item %d changed", i)
				}
			}
			if !strings.Contains(string(q.Input[4]), "function_call_output") || !strings.Contains(string(q.Input[4]), "call_1") {
				t.Error("missing tool result")
			}
			if n == 3 {
				if !strings.Contains(string(q.Input[5]), "final_answer") || !strings.Contains(string(q.Input[6]), "Continue") {
					t.Error("continuation lost native phase")
				}
			}
			txt, msg := textEvents(0, "msg_final", "Three")
			txt[0]["item"].(map[string]any)["phase"] = "final_answer"
			msg["phase"] = "final_answer"
			events := append([]fixtureEvent{created()}, txt...)
			responseSSE(w, append(events, complete(msg)))
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	c, err := NewResponses(ResponsesConfig{BaseURL: server.URL + "/v1", Model: "fixture", APIKey: "fixture-key", MaxOutputTokens: 512, NativeHistoryScope: "fixture-context"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := agent.New(agent.Config{Model: c, Tools: []agent.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	var visible strings.Builder
	r, err := a.Run(context.Background(), agent.Request{Prompt: "Add", OnEvent: func(e agent.Event) error { visible.WriteString(e.Text); return nil }})
	if err != nil || r.Text != "Three" || r.ToolCalls != 1 || toolCalls.Load() != 1 || requests.Load() != 2 || visible.String() != "Checking. Three" {
		t.Fatalf("text=%q calls=%d requests=%d err=%v", r.Text, r.ToolCalls, requests.Load(), err)
	}
	if r.Messages[1].Native == nil || r.Messages[3].Native == nil {
		t.Fatal("missing native data")
	}
	// Persist/restore caller-owned history using ordinary JSON; no implicit store.
	b, err := json.Marshal(r.Messages)
	if err != nil {
		t.Fatal(err)
	}
	var restored []agent.Message
	if err = json.Unmarshal(b, &restored); err != nil {
		t.Fatal(err)
	}
	r, err = a.Run(context.Background(), agent.Request{Prompt: "Continue", History: restored})
	if err != nil || r.Text != "Three" || requests.Load() != 3 || toolCalls.Load() != 1 {
		t.Fatalf("continuation err=%v requests=%d", err, requests.Load())
	}
}

func TestNativeReplayContextAndProjection(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); http.Error(w, "unexpected", 400) }))
	defer server.Close()
	c, err := NewResponses(ResponsesConfig{BaseURL: server.URL + "/v1", Model: "fixture", MaxOutputTokens: 100, NativeHistoryScope: "account-a"})
	if err != nil {
		t.Fatal(err)
	}
	txt, msg := textEvents(0, "msg_1", "answer")
	var b strings.Builder
	responseSSE(&b, append(append([]fixtureEvent{created()}, txt...), complete(msg)))
	r, err := readResponsesNative(context.Background(), strings.NewReader(b.String()), nil, c.native)
	if err != nil || r.Native == nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*agent.Message, *nativePayload){
		func(_ *agent.Message, p *nativePayload) { p.Context.Scope = "account-b" },
		func(_ *agent.Message, p *nativePayload) { p.Context.Endpoint = "https://other.invalid/v1" },
		func(_ *agent.Message, p *nativePayload) { p.Context.Model = "other" },
		func(m *agent.Message, _ *nativePayload) { m.Text = "changed" },
		func(_ *agent.Message, p *nativePayload) {
			p.Items = []json.RawMessage{json.RawMessage("{\"type\":\"web_search_call\",\"id\":\"ws_1\",\"status\":\"completed\"}")}
		},
	} {
		m := agent.Message{Role: agent.RoleAssistant, Text: r.Text, Native: &agent.NativeHistory{Format: r.Native.Format}}
		var p nativePayload
		if err = json.Unmarshal(r.Native.Data, &p); err != nil {
			t.Fatal(err)
		}
		mutate(&m, &p)
		m.Native.Data, err = json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Complete(context.Background(), agent.ModelRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "one"}, m, {Role: agent.RoleUser, Text: "two"}}}, nil)
		if err == nil {
			t.Fatal("invalid replay accepted")
		}
	}
	_, err = c.Complete(context.Background(), agent.ModelRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "one"}, {Role: agent.RoleAssistant, Text: "answer"}, {Role: agent.RoleUser, Text: "two"}}}, nil)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	chat, err := New(Config{BaseURL: server.URL + "/v1", Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = chat.Complete(context.Background(), agent.ModelRequest{Messages: []agent.Message{{Role: agent.RoleAssistant, Text: "answer", Native: r.Native}}}, nil)
	if !errors.Is(err, ErrUnsupported) || requests.Load() != 0 {
		t.Fatalf("foreign history sent: %v", err)
	}
}

func TestNativeStreamRejectsLostOrChangedReasoning(t *testing.T) {
	n := &nativeContext{Scope: "fixture", Model: "fixture", Endpoint: "https://example.invalid/v1"}
	for _, tc := range []struct {
		name   string
		mutate func([]fixtureEvent) []fixtureEvent
		want   error
	}{
		{"missing_encrypted", func(e []fixtureEvent) []fixtureEvent {
			delete(e[2]["item"].(map[string]any), "encrypted_content")
			return e
		}, ErrProtocol},
		{"plaintext_summary", func(e []fixtureEvent) []fixtureEvent {
			e[2]["item"].(map[string]any)["summary"] = []any{map[string]any{"type": "summary_text", "text": "fixture"}}
			return e
		}, ErrUnsupported},
		{"changed_terminal", func(e []fixtureEvent) []fixtureEvent {
			s := e[len(e)-1]["response"].(map[string]any)
			items := s["output"].([]any)
			copyItem := map[string]any{}
			for k, v := range items[0].(map[string]any) {
				copyItem[k] = v
			}
			copyItem["encrypted_content"] = "different"
			items[0] = copyItem
			return e
		}, ErrProtocol},
		{"missing_terminal", func(e []fixtureEvent) []fixtureEvent { return e[:len(e)-1] }, ErrIncomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			responseSSE(&b, tc.mutate(nativeFixture()))
			r, err := readResponsesNative(context.Background(), strings.NewReader(b.String()), nil, n)
			if !errors.Is(err, tc.want) || r.Native != nil || len(r.ToolCalls) != 0 {
				t.Fatalf("err=%v want=%v", err, tc.want)
			}
		})
	}
}
