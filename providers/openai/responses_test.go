package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	agent "github.com/commandoperator/cmdop-go-harness"
)

type fixtureEvent map[string]any

func responseSSE(w io.Writer, events []fixtureEvent) {
	for i, e := range events {
		e["sequence_number"] = i
		b, err := json.Marshal(e)
		if err != nil {
			panic(err)
		}
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], b)
	}
}

func created() fixtureEvent {
	return fixtureEvent{"type": "response.created", "response": map[string]any{"id": "resp_fixture", "status": "in_progress", "output": []any{}}}
}
func complete(items ...any) fixtureEvent {
	return fixtureEvent{"type": "response.completed", "response": map[string]any{"id": "resp_fixture", "status": "completed", "output": items, "usage": map[string]any{"input_tokens": 10, "output_tokens": 4, "total_tokens": 14}}}
}
func textEvents(index int, id, text string) ([]fixtureEvent, map[string]any) {
	initial := map[string]any{"id": id, "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}}
	empty := map[string]any{"type": "output_text", "text": "", "annotations": []any{}}
	part := map[string]any{"type": "output_text", "text": text, "annotations": []any{}}
	final := map[string]any{"id": id, "type": "message", "status": "completed", "role": "assistant", "content": []any{part}}
	return []fixtureEvent{
		{"type": "response.output_item.added", "output_index": index, "item": initial},
		{"type": "response.content_part.added", "output_index": index, "content_index": 0, "item_id": id, "part": empty},
		{"type": "response.output_text.delta", "output_index": index, "content_index": 0, "item_id": id, "delta": text},
		{"type": "response.output_text.done", "output_index": index, "content_index": 0, "item_id": id, "text": text},
		{"type": "response.content_part.done", "output_index": index, "content_index": 0, "item_id": id, "part": part},
		{"type": "response.output_item.done", "output_index": index, "item": final},
	}, final
}
func callEvents(index int, id, callID, name, args string) ([]fixtureEvent, map[string]any) {
	initial := map[string]any{"id": id, "type": "function_call", "status": "in_progress", "call_id": callID, "name": name, "arguments": ""}
	final := map[string]any{"id": id, "type": "function_call", "status": "completed", "call_id": callID, "name": name, "arguments": args}
	split := len(args) / 2
	return []fixtureEvent{
		{"type": "response.output_item.added", "output_index": index, "item": initial},
		{"type": "response.function_call_arguments.delta", "output_index": index, "item_id": id, "delta": args[:split]},
		{"type": "response.function_call_arguments.delta", "output_index": index, "item_id": id, "delta": args[split:]},
		{"type": "response.function_call_arguments.done", "output_index": index, "item_id": id, "arguments": args},
		{"type": "response.output_item.done", "output_index": index, "item": final},
	}, final
}
func runResponseFixture(ctx context.Context, events []fixtureEvent, emit func(string) error) (agent.ModelResponse, error) {
	var b strings.Builder
	responseSSE(&b, events)
	return readResponses(ctx, strings.NewReader(b.String()), emit)
}
func responsesClient(t *testing.T, h http.HandlerFunc) *ResponsesClient {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c, err := NewResponses(ResponsesConfig{BaseURL: s.URL + "/proxy/v1", Model: "fixture-model", APIKey: "fixture-key", MaxOutputTokens: 512})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestResponsesToolRoundTrip(t *testing.T) {
	type args struct {
		A int `json:"a"`
	}
	tool, err := agent.NewTool(agent.ToolSpec{Name: "add", Description: "Add one", InputSchema: json.RawMessage(`{"type":"object","properties":{"a":{"type":"integer","maximum":9007199254740993}},"required":["a"],"additionalProperties":false}`)}, func(_ context.Context, in args) (int, error) {
		if in.A < 0 {
			return 0, errors.New("private-detail")
		}
		return in.A + 1, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	t.Setenv("OPENAI_API_KEY", "ambient-fixture")
	c := responsesClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		if r.URL.Path != "/proxy/v1/responses" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("unexpected endpoint or auth")
		}
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		var q map[string]any
		if err := dec.Decode(&q); err != nil {
			t.Error(err)
			http.Error(w, "bad", 400)
			return
		}
		if q["model"] != "fixture-model" || q["stream"] != true || q["store"] != false || q["background"] != false || q["max_output_tokens"] != json.Number("512") || q["truncation"] != "disabled" || q["previous_response_id"] != nil || q["conversation"] != nil {
			t.Errorf("incorrect stateless request %v", q)
		}
		tools, ok := q["tools"].([]any)
		if !ok || len(tools) != 1 {
			t.Error("missing tools")
			http.Error(w, "bad", 400)
			return
		}
		f := tools[0].(map[string]any)
		if f["type"] != "function" || f["name"] != "add" || f["strict"] != false {
			t.Error("tool mapping")
		}
		schema := f["parameters"].(map[string]any)
		if schema["properties"].(map[string]any)["a"].(map[string]any)["maximum"] != json.Number("9007199254740993") {
			t.Error("schema number rounded")
		}
		input, ok := q["input"].([]any)
		if !ok || len(input) < 2 {
			t.Error("missing input")
			http.Error(w, "bad", 400)
			return
		}
		if input[0].(map[string]any)["role"] != "system" || input[1].(map[string]any)["role"] != "user" {
			t.Error("system/user mapping")
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		events := []fixtureEvent{created()}
		switch n {
		case 1:
			if len(input) != 2 {
				t.Error("unexpected initial history")
			}
			txt, msg := textEvents(0, "msg_1", "Working. ")
			one, call1 := callEvents(1, "fc_1", "call_1", "add", `{"a":2}`)
			two, call2 := callEvents(2, "fc_2", "call_2", "add", `{"a":-1}`)
			events = append(events, txt...)
			events = append(events, one...)
			events = append(events, two...)
			events = append(events, complete(msg, call1, call2))
		case 2:
			if len(input) != 7 {
				t.Errorf("history length %d", len(input))
				return
			}
			msg := input[2].(map[string]any)
			call1, call2 := input[3].(map[string]any), input[4].(map[string]any)
			out1, out2 := input[5].(map[string]any), input[6].(map[string]any)
			if msg["role"] != "assistant" || msg["content"] != "Working. " || call1["type"] != "function_call" || call1["call_id"] != "call_1" || call2["call_id"] != "call_2" || call1["arguments"] != `{"a":2}` || out1["type"] != "function_call_output" || out1["call_id"] != "call_1" || out1["output"] != "3" || out2["call_id"] != "call_2" || out2["output"] != `{"error":"tool execution failed"}` {
				t.Errorf("incorrect replay %v", input)
			}
			txt, msg2 := textEvents(0, "msg_2", "Three")
			events = append(events, txt...)
			events = append(events, complete(msg2))
		default:
			t.Error("unexpected extra request")
			return
		}
		responseSSE(w, events)
	})
	a, err := agent.New(agent.Config{Model: c, Tools: []agent.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	var streamed strings.Builder
	res, err := a.Run(context.Background(), agent.Request{Prompt: "Add", History: []agent.Message{{Role: agent.RoleSystem, Text: "Be concise"}}, OnEvent: func(e agent.Event) error {
		if e.Kind == agent.EventText {
			streamed.WriteString(e.Text)
		}
		return nil
	}})
	if err != nil || res.Text != "Three" || streamed.String() != "Working. Three" || res.ToolCalls != 2 || len(res.Usage) != 2 || res.Usage[1].Usage.TotalTokens != 14 || requests.Load() != 2 {
		t.Fatalf("result=%+v stream=%q requests=%d err=%v", res, streamed.String(), requests.Load(), err)
	}
}

func TestResponsesRejectIncompleteOrUnsupported(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func([]fixtureEvent, map[string]any) []fixtureEvent
		want   error
	}{
		{"missing_terminal", func(e []fixtureEvent, _ map[string]any) []fixtureEvent { return e[:len(e)-1] }, ErrIncomplete},
		{"missing_item_done", func(e []fixtureEvent, _ map[string]any) []fixtureEvent { return append(e[:len(e)-2], e[len(e)-1]) }, ErrIncomplete},
		{"missing_arguments_done", func(e []fixtureEvent, _ map[string]any) []fixtureEvent { return append(e[:4], e[5:]...) }, ErrProtocol},
		{"mismatch_arguments", func(e []fixtureEvent, _ map[string]any) []fixtureEvent { e[4]["arguments"] = "{\"a\":9}"; return e }, ErrProtocol},
		{"mismatch_snapshot", func(e []fixtureEvent, f map[string]any) []fixtureEvent {
			bad := map[string]any{}
			for k, v := range f {
				bad[k] = v
			}
			bad["call_id"] = "changed"
			e[len(e)-1] = complete(bad)
			return e
		}, ErrProtocol},
		{"wrong_response", func(e []fixtureEvent, _ map[string]any) []fixtureEvent {
			e[len(e)-1]["response"].(map[string]any)["id"] = "other"
			return e
		}, ErrProtocol},
		{"reasoning", func(e []fixtureEvent, _ map[string]any) []fixtureEvent {
			e[1]["item"] = map[string]any{"id": "rs_1", "type": "reasoning", "status": "in_progress"}
			return e
		}, ErrUnsupported},
		{"hosted_tool", func(e []fixtureEvent, _ map[string]any) []fixtureEvent {
			e[1]["item"] = map[string]any{"id": "ws_1", "type": "web_search_call", "status": "in_progress"}
			return e
		}, ErrUnsupported},
		{"async_call", func(e []fixtureEvent, _ map[string]any) []fixtureEvent {
			e[1]["item"].(map[string]any)["async"] = true
			return e
		}, ErrUnsupported},
		{"provider_error", func(e []fixtureEvent, _ map[string]any) []fixtureEvent {
			return append(e[:3], fixtureEvent{"type": "error", "message": "private-detail"})
		}, ErrRemote},
		{"incomplete", func(e []fixtureEvent, _ map[string]any) []fixtureEvent {
			e[len(e)-1]["type"] = "response.incomplete"
			return e
		}, ErrIncomplete},
		{"bad_usage", func(e []fixtureEvent, _ map[string]any) []fixtureEvent {
			e[len(e)-1]["response"].(map[string]any)["usage"] = map[string]any{"input_tokens": -1}
			return e
		}, ErrProtocol},
		{"oversized_arguments", func(e []fixtureEvent, _ map[string]any) []fixtureEvent {
			e[2]["delta"] = strings.Repeat("x", maxArguments+1)
			return e
		}, ErrLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call, final := callEvents(0, "fc_1", "call_1", "add", `{"a":2}`)
			events := append([]fixtureEvent{created()}, call...)
			events = append(events, complete(final))
			events = tc.mutate(events, final)
			res, err := runResponseFixture(context.Background(), events, nil)
			if !errors.Is(err, tc.want) || len(res.ToolCalls) != 0 || strings.Contains(fmt.Sprint(err), "private-detail") {
				t.Fatalf("result=%+v err=%v want=%v", res, err, tc.want)
			}
		})
	}
}

func TestResponsesTextLifecycleAndCancellation(t *testing.T) {
	txt, final := textEvents(0, "msg_1", "hello")
	events := append([]fixtureEvent{created()}, txt...)
	events = append(events, complete(final))
	want := errors.New("observer stop")
	_, err := runResponseFixture(context.Background(), events, func(string) error { return want })
	if !errors.Is(err, want) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err = runResponseFixture(ctx, events, func(string) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	events[4]["text"] = "different"
	_, err = runResponseFixture(context.Background(), events, nil)
	if !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
}

func TestResponsesInvalidHistoryBeforeNetwork(t *testing.T) {
	c := responsesClient(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid history sent") })
	for _, history := range [][]agent.Message{
		nil,
		{{Role: agent.RoleAssistant, Text: "invalid"}},
		{{Role: agent.RoleUser, Text: "ask"}, {Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "call", Name: "add", Arguments: "{}"}}}},
		{{Role: agent.RoleUser, Text: "ask"}, {Role: agent.RoleTool, ToolCallID: "missing", Text: "3"}},
	} {
		_, err := c.Complete(context.Background(), agent.ModelRequest{Messages: history}, nil)
		if !errors.Is(err, ErrProtocol) {
			t.Fatal(err)
		}
	}
	if _, err := NewResponses(ResponsesConfig{BaseURL: "https://example.invalid/v1", Model: "fixture"}); err == nil {
		t.Fatal("missing output limit accepted")
	}
}
