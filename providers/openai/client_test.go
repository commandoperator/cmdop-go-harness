package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agent "github.com/commandoperator/cmdop-go-harness"
)

func sse(w http.ResponseWriter, payloads ...string) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	for _, p := range payloads {
		fmt.Fprintf(w, "data: %s\n\n", p)
	}
}

func clientFor(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	c, err := New(Config{BaseURL: s.URL + "/v1", Model: "fixture-model", APIKey: "fixture-key", IncludeUsage: true})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const finishText = `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
const finishTools = `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`

func TestAgentRoundTrip(t *testing.T) {
	type args struct {
		A int `json:"a"`
		B int `json:"b"`
	}
	tool, err := agent.NewTool(agent.ToolSpec{Name: "add", Description: "Add", InputSchema: json.RawMessage(`{"type":"object","required":["a","b"],"properties":{"a":{"type":"integer"},"b":{"type":"integer"}}}`)}, func(_ context.Context, in args) (int, error) { return in.A + in.B, nil })
	if err != nil {
		t.Fatal(err)
	}
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fixture-key" || r.Header.Get("Accept") != "text/event-stream" {
			t.Error("wrong request")
		}
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad", 400)
			return
		}
		if req.Model != "fixture-model" || !req.Stream || req.StreamOptions == nil || !req.StreamOptions.IncludeUsage || len(req.Tools) != 1 {
			t.Error("wrong options")
		}
		switch len(req.Messages) {
		case 1:
			sse(w, `{"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call-","type":"function","function":{"name":"ad","arguments":"{\"a\":2,"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"one","function":{"name":"d","arguments":"\"b\":3}"}}]}}]}`, finishTools,
				`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`, "[DONE]")
		case 3:
			assistant, result := req.Messages[1], req.Messages[2]
			if len(assistant.ToolCalls) != 1 || assistant.ToolCalls[0].ID != "call-one" || assistant.ToolCalls[0].Function.Name != "add" || result.Role != agent.RoleTool || result.ToolCallID != "call-one" || result.Content != "5" {
				t.Error("incorrect tool history")
			}
			sse(w, `{"choices":[{"index":0,"delta":{"content":"Five"}}]}`, finishText,
				`{"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":2,"total_tokens":22}}`, "[DONE]")
		default:
			t.Error("unexpected history")
			http.Error(w, "bad", 400)
		}
	})
	a, err := agent.New(agent.Config{Model: c, Tools: []agent.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	var streamed strings.Builder
	res, err := a.Run(context.Background(), agent.Request{Prompt: "add", OnEvent: func(e agent.Event) error {
		if e.Kind == agent.EventText {
			streamed.WriteString(e.Text)
		}
		return nil
	}})
	if err != nil || res.Text != "Five" || streamed.String() != "Five" || res.ToolCalls != 1 || len(res.Usage) != 2 || res.Usage[1].Usage.TotalTokens != 22 {
		t.Fatalf("%+v %v stream=%q", res, err, streamed.String())
	}
}

func TestStreamInterleavedTools(t *testing.T) {
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": keepalive\r\n\r\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\r\ndata: \"delta\":{\"tool_calls\":[{\"index\":1,\"id\":\"b\",\"function\":{\"name\":\"second\",\"arguments\":\"{}\"}},{\"index\":0,\"id\":\"a\",\"function\":{\"name\":\"first\",\"arguments\":\"{}\"}}]}}]}\r\n\r\n")
		fmt.Fprintf(w, "data: %s\r\n\r\ndata: [DONE]\r\n\r\n", finishTools)
	})
	res, err := c.Complete(context.Background(), agent.ModelRequest{}, nil)
	if err != nil || len(res.ToolCalls) != 2 || res.ToolCalls[0].ID != "a" || res.ToolCalls[1].ID != "b" || res.Usage != nil {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestStreamFailures(t *testing.T) {
	partial := `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"add","arguments":"{}"}}]}}]}`
	for _, tc := range []struct {
		name    string
		payload []string
		want    error
	}{
		{"missing_done", []string{partial, finishTools}, ErrIncomplete},
		{"missing_finish", []string{partial, "[DONE]"}, ErrIncomplete},
		{"length", []string{partial, `{"choices":[{"index":0,"finish_reason":"length"}]}`, "[DONE]"}, ErrIncomplete},
		{"remote", []string{partial, `{"error":{"message":"private-detail"}}`, "[DONE]"}, ErrRemote},
		{"malformed", []string{partial, "not json", "[DONE]"}, ErrProtocol},
		{"missing_index", []string{`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"a","function":{"name":"add","arguments":"{}"}}]}}]}`, finishTools, "[DONE]"}, ErrProtocol},
		{"index_gap", []string{`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"a","function":{"name":"add","arguments":"{}"}}]}}]}`, finishTools, "[DONE]"}, ErrProtocol},
		{"wrong_finish", []string{partial, finishText, "[DONE]"}, ErrProtocol},
		{"reasoning", []string{`{"choices":[{"index":0,"delta":{"reasoning_content":"opaque"}}]}`, partial, finishTools, "[DONE]"}, ErrUnsupported},
		{"bad_usage", []string{`{"choices":[],"usage":{"total_tokens":-1}}`, "[DONE]"}, ErrProtocol},
		{"overlong_arguments", []string{`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"add","arguments":"` + strings.Repeat("x", maxArguments+1) + `"}}]}}]}`, finishTools, "[DONE]"}, ErrLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := clientFor(t, func(w http.ResponseWriter, r *http.Request) { sse(w, tc.payload...) })
			res, err := c.Complete(context.Background(), agent.ModelRequest{Tools: []agent.ToolSpec{{Name: "add", InputSchema: json.RawMessage(`{"type":"object"}`)}}}, nil)
			if !errors.Is(err, tc.want) || len(res.ToolCalls) != 0 || strings.Contains(fmt.Sprint(err), "private-detail") {
				t.Fatalf("%+v %v want %v", res, err, tc.want)
			}
		})
	}
}

func TestHTTPAndRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("redirect followed") }))
	defer target.Close()
	for _, status := range []int{401, 429, 500, 307} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
				if status == 307 {
					w.Header().Set("Location", target.URL)
				}
				w.WriteHeader(status)
				fmt.Fprint(w, "private-detail")
			})
			_, err := c.Complete(context.Background(), agent.ModelRequest{}, nil)
			var e *HTTPError
			if !errors.As(err, &e) || e.StatusCode != status || strings.Contains(fmt.Sprint(err), "private-detail") {
				t.Fatal(err)
			}
		})
	}
}

func TestCallbackAndCancellation(t *testing.T) {
	stop := errors.New("stop")
	c := clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{"choices":[{"index":0,"delta":{"content":"hello"}}]}`, finishText, "[DONE]")
	})
	_, err := c.Complete(context.Background(), agent.ModelRequest{}, func(string) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	c = clientFor(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = c.Complete(ctx, agent.ModelRequest{}, func(string) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestConfig(t *testing.T) {
	for _, base := range []string{"", "http://example.com/v1", "https://u:pw@example.com/v1", "https://example.com/v1?k=secret", "https://example.com/v1#x", "ftp://example.com"} {
		if _, err := New(Config{BaseURL: base, Model: "model"}); err == nil {
			t.Errorf("accepted invalid endpoint %q", base)
		}
	}
	for _, base := range []string{"https://api.openai.com/v1", "https://openrouter.ai/api/v1", "http://localhost:11434/v1", "http://127.0.0.1:1234/v1"} {
		if _, err := New(Config{BaseURL: base, Model: "model"}); err != nil {
			t.Errorf("rejected valid endpoint: %v", err)
		}
	}
}

func TestSDKExplicitConfiguration(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "fixture-ambient-key")
	t.Setenv("OPENAI_ADMIN_KEY", "fixture-admin-key")
	t.Setenv("OPENAI_BASE_URL", "http://127.0.0.1:1")
	t.Setenv("OPENAI_ORG_ID", "fixture-org")
	t.Setenv("OPENAI_PROJECT_ID", "fixture-project")
	t.Setenv("OPENAI_CUSTOM_HEADERS", "X-Fixture-Extra:should-not-send")
	for _, key := range []string{"", "explicit-fixture-key"} {
		t.Run(fmt.Sprintf("key=%t", key != ""), func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				want := ""
				if key != "" {
					want = "Bearer " + key
				}
				if r.URL.Path != "/proxy/v1/chat/completions" || r.Header.Get("Authorization") != want ||
					r.Header.Get("OpenAI-Organization") != "" || r.Header.Get("OpenAI-Project") != "" ||
					r.Header.Get("X-Fixture-Extra") != "" {
					t.Error("ambient configuration applied")
				}
				w.WriteHeader(429)
				fmt.Fprint(w, "private fixture")
			}))
			defer s.Close()
			c, err := New(Config{BaseURL: s.URL + "/proxy/v1/", Model: "fixture", APIKey: key})
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Complete(context.Background(), agent.ModelRequest{}, nil)
			var he *HTTPError
			if !errors.As(err, &he) || he.StatusCode != 429 || calls.Load() != 1 || strings.Contains(fmt.Sprint(err), "private fixture") {
				t.Fatalf("calls=%d err=%v", calls.Load(), err)
			}
		})
	}
}

func TestSDKStrictTerminalFrames(t *testing.T) {
	prefix := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\ndata: " + finishText + "\n\n"
	for _, tc := range []struct {
		name, body string
		want       error
	}{
		{"named_error_empty", prefix + "event: error\n\ndata: [DONE]\n\n", ErrRemote},
		{"named_error_json", prefix + "event: error\ndata: {\"message\":\"fixture\"}\n\ndata: [DONE]\n\n", ErrRemote},
		{"unframed_done", prefix + "data: [DONE]\n", ErrIncomplete},
		{"not_exact_done", prefix + "data: [DONE]junk\n\n", ErrProtocol},
		{"oversized_frame", "data: " + strings.Repeat("x", maxEventBytes) + "\n\n", ErrLimit},
		{"oversized_stream", strings.Repeat(": "+strings.Repeat("x", 1024)+"\n", maxWireBytes/1024+1), ErrLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := readStream(context.Background(), strings.NewReader(tc.body), false, nil)
			if !errors.Is(err, tc.want) || len(res.ToolCalls) != 0 {
				t.Fatalf("%+v err=%v want=%v", res, err, tc.want)
			}
		})
	}
}
