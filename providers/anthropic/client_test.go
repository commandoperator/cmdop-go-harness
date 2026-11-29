package anthropic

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
	"time"

	agent "github.com/commandoperator/cmdop-go-harness"
)

func send(w http.ResponseWriter, parts ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, p := range parts {
		fmt.Fprintf(w, "data: %s\n\n", p)
	}
}
func fixture(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c, err := New(Config{BaseURL: s.URL + "/v1", Model: "fixture", APIKey: "test-key", MaxTokens: 100})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const start = "{\"type\":\"message_start\",\"message\":{\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":1,\"cache_read_input_tokens\":3,\"cache_creation_input_tokens\":2}}}"
const textStart = "{\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}"
const textDelta = "{\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello\"}}"
const blockStop = "{\"type\":\"content_block_stop\",\"index\":0}"
const finish = "{\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":7}}"
const stop = "{\"type\":\"message_stop\"}"
const toolStart = "{\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"call-1\",\"name\":\"add\",\"input\":{}}}"
const toolFinish = "{\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":8}}"

func simpleRequest() agent.ModelRequest {
	return agent.ModelRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "Hello"}}}
}

func TestTextUsageAndHeaders(t *testing.T) {
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "test-key" || r.Header.Get("anthropic-version") != "2023-06-01" {
			t.Error("wrong request headers/path")
		}
		var q request
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.Model != "fixture" || q.MaxTokens != 100 || !q.Stream || len(q.Messages) != 1 {
			t.Errorf("request=%+v err=%v", q, err)
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		fmt.Fprintf(w, "event: message_start\r\ndata: %s\r\n\r\n: keepalive\r\n\r\n", start)
		fmt.Fprintf(w, "data: %s\r\n\r\nevent: ping\r\ndata: {\"type\":\"ping\"}\r\n\r\n", textStart)
		fmt.Fprintf(w, "event: content_block_delta\r\ndata: {\"type\":\"content_block_delta\",\"index\":0,\r\ndata: \"delta\":{\"type\":\"text_delta\",\"text\":\"Hello\"}}\r\n\r\n")
		for _, p := range []string{blockStop, finish, stop} {
			fmt.Fprintf(w, "data: %s\r\n\r\n", p)
		}
	})
	var b strings.Builder
	r, err := c.Complete(context.Background(), simpleRequest(), func(s string) error { b.WriteString(s); return nil })
	if err != nil || r.Text != "Hello" || b.String() != "Hello" || r.Usage == nil || r.Usage.InputTokens != 15 || r.Usage.OutputTokens != 7 || r.Usage.TotalTokens != 22 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestAgentTwoToolsAndErrorRoundTrip(t *testing.T) {
	type input struct{ A int }
	tool, err := agent.NewTool(agent.ToolSpec{Name: "add", Description: "Add one", InputSchema: json.RawMessage("{\"type\":\"object\",\"required\":[\"A\"]}")}, func(_ context.Context, in input) (int, error) {
		if in.A < 0 {
			return 0, errors.New("private-detail")
		}
		return in.A + 1, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		var q request
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			http.Error(w, "bad", 400)
			return
		}
		if q.System != "Be concise" || len(q.Tools) != 1 || q.Tools[0].Name != "add" {
			t.Error("system or tool missing")
		}
		switch len(q.Messages) {
		case 1:
			send(w, start, textStart, textDelta, blockStop,
				"{\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"call-1\",\"name\":\"add\",\"input\":{}}}",
				"{\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"A\\\":\"}}",
				"{\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"2}\"}}",
				"{\"type\":\"content_block_stop\",\"index\":1}",
				"{\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"tool_use\",\"id\":\"call-2\",\"name\":\"add\",\"input\":{\"A\":-1}}}",
				"{\"type\":\"content_block_stop\",\"index\":2}", toolFinish, stop)
		case 3:
			a, results := q.Messages[1], q.Messages[2]
			if a.Role != "assistant" || len(a.Content) != 3 || a.Content[0].Text != "Hello" || a.Content[1].ID != "call-1" || a.Content[2].ID != "call-2" {
				t.Error("assistant blocks wrong")
			}
			if results.Role != "user" || len(results.Content) != 2 {
				t.Error("tool results not grouped")
				http.Error(w, "bad", 400)
				return
			}
			one, two := results.Content[0], results.Content[1]
			if one.ToolUseID != "call-1" || one.Content == nil || *one.Content != "3" || one.IsError || two.ToolUseID != "call-2" || !two.IsError || two.Content == nil || strings.Contains(*two.Content, "private-detail") {
				t.Error("tool results wrong")
			}
			send(w, start, textStart, textDelta, blockStop, finish, stop)
		default:
			t.Error("wrong history")
			http.Error(w, "bad", 400)
		}
	})
	a, err := agent.New(agent.Config{Model: c, Tools: []agent.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := a.Run(context.Background(), agent.Request{Prompt: "Add", History: []agent.Message{{Role: agent.RoleSystem, Text: "Be concise"}}})
	if err != nil || res.ToolCalls != 2 || res.Text != "Hello" || len(res.Usage) != 2 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestBadStreamsNeverReturnPartialTools(t *testing.T) {
	for _, tc := range []struct {
		name   string
		events []string
		want   error
	}{
		{"missing_stop", []string{start, toolStart, blockStop, toolFinish}, ErrIncomplete},
		{"missing_reason", []string{start, toolStart, blockStop, stop}, ErrIncomplete},
		{"unfinished_block", []string{start, toolStart, toolFinish, stop}, ErrProtocol},
		{"wrong_index", []string{start, toolStart, "{\"type\":\"content_block_stop\",\"index\":1}", toolFinish, stop}, ErrProtocol},
		{"max_tokens", []string{start, toolStart, blockStop, "{\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"max_tokens\"}}", stop}, ErrIncomplete},
		{"remote_error", []string{start, toolStart, blockStop, "{\"type\":\"error\",\"error\":{\"message\":\"private-detail\"}}"}, ErrRemote},
		{"thinking", []string{start, "{\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\"}}"}, ErrUnsupported},
		{"text_after_tool", []string{start, toolStart, blockStop, "{\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"text\",\"text\":\"late\"}}"}, ErrUnsupported},
		{"bad_json", []string{start, toolStart, "{\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\"}}", blockStop}, ErrProtocol},
		{"too_long", []string{start, toolStart, "{\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"" + strings.Repeat("x", maxArguments+1) + "\"}}"}, ErrLimit},
		{"wrong_reason", []string{start, toolStart, blockStop, finish, stop}, ErrProtocol},
		{"duplicate_start", []string{start, start}, ErrProtocol},
		{"negative_usage", []string{start, textStart, textDelta, blockStop, "{\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":-1}}", stop}, ErrProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fixture(t, func(w http.ResponseWriter, r *http.Request) { send(w, tc.events...) })
			res, err := c.Complete(context.Background(), simpleRequest(), nil)
			if !errors.Is(err, tc.want) || len(res.ToolCalls) != 0 || strings.Contains(fmt.Sprint(err), "private-detail") {
				t.Fatalf("%+v %v want %v", res, err, tc.want)
			}
		})
	}
}

func TestHTTPAndNoRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("redirect followed") }))
	defer target.Close()
	for _, status := range []int{401, 429, 529, 307} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				if status == 307 {
					w.Header().Set("Location", target.URL)
				}
				w.WriteHeader(status)
				fmt.Fprint(w, "private-detail")
			})
			_, err := c.Complete(context.Background(), simpleRequest(), nil)
			var he *HTTPError
			if !errors.As(err, &he) || he.StatusCode != status || strings.Contains(fmt.Sprint(err), "private-detail") {
				t.Fatal(err)
			}
		})
	}
}

func TestCallbackAndCancellation(t *testing.T) {
	want := errors.New("observer stopped")
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		send(w, start, textStart, textDelta, blockStop, finish, stop)
	})
	_, err := c.Complete(context.Background(), simpleRequest(), func(string) error { return want })
	if !errors.Is(err, want) {
		t.Fatal(err)
	}
	c = fixture(t, func(w http.ResponseWriter, r *http.Request) {
		send(w, start, textStart, textDelta)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = c.Complete(ctx, simpleRequest(), func(string) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestInvalidHistoryAndConfig(t *testing.T) {
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) { t.Error("invalid history sent") })
	for _, ms := range [][]agent.Message{
		nil,
		{{Role: agent.RoleAssistant, Text: "start"}},
		{{Role: agent.RoleUser, Text: "x"}, {Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "id", Name: "add", Arguments: "{}"}}}},
		{{Role: agent.RoleUser, Text: "x"}, {Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "id", Name: "add", Arguments: "{}"}}}, {Role: agent.RoleTool, ToolCallID: "wrong"}},
	} {
		_, err := c.Complete(context.Background(), agent.ModelRequest{Messages: ms}, nil)
		if !errors.Is(err, ErrProtocol) {
			t.Fatal(err)
		}
	}
	for _, base := range []string{"", "http://example.com/v1", "https://u:pw@example.com/v1", "https://example.com/v1?k=x", "https://example.com#x"} {
		if _, err := New(Config{BaseURL: base, Model: "model", APIKey: "test-key", MaxTokens: 10}); err == nil {
			t.Errorf("accepted %q", base)
		}
	}
	if _, err := New(Config{BaseURL: "https://api.anthropic.com/v1", Model: "model", APIKey: "test-key"}); err == nil {
		t.Error("missing output budget")
	}
}

func TestSDKExplicitCredentialsAndNoRetries(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "fixture-environment-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "fixture-environment-token")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")
	t.Setenv("ANTHROPIC_PROFILE", "nonexistent-fixture-profile")
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/proxy/v1/messages" || r.Header.Get("x-api-key") != "test-key" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("anthropic-version") != "2023-06-01" ||
			r.Header.Get("traceparent") != "" {
			t.Error("explicit endpoint, credentials or telemetry policy changed")
		}
		w.WriteHeader(http.StatusTooManyRequests)
		// Malformed JSON is deliberately returned; status must still be preserved.
		fmt.Fprint(w, "fixture-private-error")
	}))
	defer s.Close()
	c, err := New(Config{BaseURL: s.URL + "/proxy/v1/", Model: "fixture", APIKey: "test-key", MaxTokens: 100})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Complete(context.Background(), simpleRequest(), nil)
	var he *HTTPError
	if !errors.As(err, &he) || he.StatusCode != http.StatusTooManyRequests || requests.Load() != 1 ||
		strings.Contains(fmt.Sprint(err), "fixture-private-error") {
		t.Fatalf("requests=%d err=%v", requests.Load(), err)
	}
}

func TestSDKStreamFramingBounds(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       error
	}{
		{"mismatched_event", "event: message_stop\ndata: " + start + "\n\n", ErrProtocol},
		{"error_event_without_data", "event: error\n\n", ErrRemote},
		{"oversized_frame", "data: " + strings.Repeat("x", maxEventBytes) + "\n\n", ErrLimit},
		{"oversized_stream", strings.Repeat(": "+strings.Repeat("x", 1024)+"\n", maxWireBytes/1024+1), ErrLimit},
		{"unframed_terminal", "data: " + start + "\n\ndata: " + textStart + "\n\ndata: " + textDelta + "\n\ndata: " + blockStop + "\n\ndata: " + finish + "\n\ndata: " + stop + "\n", ErrIncomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := readStream(context.Background(), strings.NewReader(tc.body), nil)
			if !errors.Is(err, tc.want) || len(r.ToolCalls) != 0 {
				t.Fatalf("result=%+v err=%v", r, err)
			}
		})
	}
}

type countingBody struct {
	bytes  int
	closed int
}

func (b *countingBody) Read(p []byte) (int, error) {
	// An effectively endless malformed error body, bounded by the adapter.
	for i := range p {
		p[i] = 'x'
	}
	b.bytes += len(p)
	if b.bytes > maxErrorBytes+4096 {
		return 0, io.ErrUnexpectedEOF
	}
	return len(p), nil
}
func (b *countingBody) Close() error { b.closed++; return nil }

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSDKErrorBodyBoundAndClose(t *testing.T) {
	body := &countingBody{}
	h := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 502, Header: make(http.Header), Body: body, Request: r}, nil
	})}
	c, err := New(Config{BaseURL: "https://example.invalid/v1", Model: "fixture", APIKey: "test-key", MaxTokens: 100, HTTPClient: h})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Complete(context.Background(), simpleRequest(), nil)
	var he *HTTPError
	if !errors.As(err, &he) || he.StatusCode != 502 || body.bytes != maxErrorBytes || body.closed != 1 {
		t.Fatalf("error=%v read=%d close=%d", err, body.bytes, body.closed)
	}
}

func TestRejectForeignNativeHistory(t *testing.T) {
	c := fixture(t, func(http.ResponseWriter, *http.Request) { t.Error("foreign history sent") })
	_, err := c.Complete(context.Background(), agent.ModelRequest{Messages: []agent.Message{
		{Role: agent.RoleUser, Text: "one"},
		{Role: agent.RoleAssistant, Text: "answer", Native: &agent.NativeHistory{Format: "openai.responses.items.v1", Data: json.RawMessage("{}")}},
		{Role: agent.RoleUser, Text: "two"},
	}}, nil)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
}
