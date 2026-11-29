package gemini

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

const exact = "9007199254740993"
const callFrame = `{"responseId":"fixture","candidates":[{"content":{"role":"model","parts":[{"text":"Checking. "},{"functionCall":{"id":"provider-call","name":"add","args":{"n":9007199254740993}},"thoughtSignature":"AQIDBA=="},{"functionCall":{"name":"add","args":{"n":-1}}}]}}]}`
const stopFrame = `{"responseId":"fixture","candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4,"thoughtsTokenCount":2,"totalTokenCount":16}}`
const finalFrame = `{"responseId":"fixture-next","candidates":[{"content":{"role":"model","parts":[{"text":"Done","thoughtSignature":"BQYHCA=="}]},"finishReason":"STOP"}]}`

func send(w io.Writer, frames ...string) {
	for _, f := range frames {
		fmt.Fprintf(w, "data: %s\n\n", f)
	}
}
func config(url string) Config {
	return Config{BaseURL: url + "/v1beta", Model: "fixture", APIKey: "fixture-key", NativeHistoryScope: "fixture-account-context", MaxOutputTokens: 512}
}
func newClient(t *testing.T, cfg Config) *Client {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestGeminiRoundTrip(t *testing.T) {
	type args struct {
		N int64 `json:"n"`
	}
	var calls, requests atomic.Int32
	tool, err := agent.NewTool(agent.ToolSpec{Name: "add", Description: "Add", InputSchema: json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer","maximum":9007199254740993}},"required":["n"]}`)}, func(_ context.Context, in args) (int64, error) {
		calls.Add(1)
		if in.N < 0 {
			return 0, errors.New("private-fixture")
		}
		if in.N != 9007199254740993 {
			t.Errorf("rounded argument %d", in.N)
		}
		return in.N, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_API_KEY", "ambient-fixture")
	t.Setenv("GEMINI_API_KEY", "ambient-fixture")
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		if r.URL.Path != "/v1beta/models/fixture:streamGenerateContent" || r.URL.Query().Get("alt") != "sse" || r.Header.Get("x-goog-api-key") != "fixture-key" || r.URL.Query().Get("key") != "" {
			t.Error("wrong request endpoint/auth")
		}
		d := json.NewDecoder(r.Body)
		d.UseNumber()
		var q map[string]any
		if err := d.Decode(&q); err != nil {
			t.Error(err)
			http.Error(w, "invalid", 400)
			return
		}
		tools := q["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)
		schema := tools[0].(map[string]any)["parametersJsonSchema"].(map[string]any)
		if schema["properties"].(map[string]any)["n"].(map[string]any)["maximum"] != json.Number(exact) {
			t.Error("schema precision lost")
		}
		g := q["generationConfig"].(map[string]any)
		if g["candidateCount"] != json.Number("1") || g["maxOutputTokens"] != json.Number("512") {
			t.Error("generation configuration")
		}
		if q["systemInstruction"] == nil {
			t.Error("system instruction missing")
		}
		contents := q["contents"].([]any)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		switch n {
		case 1:
			if len(contents) != 1 {
				t.Error("initial contents")
			}
			send(w, callFrame, stopFrame)
		case 2, 3:
			want := 3
			if n == 3 {
				want = 5
			}
			if len(contents) != want {
				t.Errorf("content count %d want %d", len(contents), want)
				return
			}
			model := contents[1].(map[string]any)
			parts := model["parts"].([]any)
			p1 := parts[1].(map[string]any)
			f1 := p1["functionCall"].(map[string]any)
			p2 := parts[2].(map[string]any)["functionCall"].(map[string]any)
			if model["role"] != "model" || p1["thoughtSignature"] != "AQIDBA==" || f1["id"] != "provider-call" || f1["args"].(map[string]any)["n"] != json.Number(exact) || p2["id"] != nil {
				t.Error("native signature or call id/argument changed")
			}
			fr := contents[2].(map[string]any)
			outs := fr["parts"].([]any)
			if len(outs) != 2 || fr["role"] != "user" {
				t.Error("results not grouped")
				return
			}
			one := outs[0].(map[string]any)["functionResponse"].(map[string]any)
			two := outs[1].(map[string]any)["functionResponse"].(map[string]any)
			if one["id"] != "provider-call" || one["name"] != "add" || one["response"].(map[string]any)["output"] != exact || two["id"] != nil || two["response"].(map[string]any)["error"] != "tool execution failed" {
				t.Errorf("incorrect tool result mapping %v", outs)
			}
			if n == 3 && contents[3].(map[string]any)["parts"].([]any)[0].(map[string]any)["thoughtSignature"] != "BQYHCA==" {
				t.Error("final native signature lost")
			}
			send(w, finalFrame)
		default:
			t.Error("unexpected additional request")
		}
	}))
	defer s.Close()
	c := newClient(t, config(s.URL))
	a, err := agent.New(agent.Config{Model: c, Tools: []agent.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	var visible strings.Builder
	r, err := a.Run(context.Background(), agent.Request{Prompt: "Add", History: []agent.Message{{Role: agent.RoleSystem, Text: "Use tools"}}, OnEvent: func(e agent.Event) error { visible.WriteString(e.Text); return nil }})
	if err != nil || r.Text != "Done" || calls.Load() != 2 || requests.Load() != 2 || r.ToolCalls != 2 || visible.String() != "Checking. Done" || len(r.Usage) != 1 || r.Usage[0].Usage.OutputTokens != 6 {
		t.Fatalf("text=%q calls=%d reqs=%d err=%v", r.Text, calls.Load(), requests.Load(), err)
	}
	if r.Messages[2].Native == nil || r.Messages[2].ToolCalls[1].ID == "" || r.Messages[2].ToolCalls[1].ID == "provider-call" {
		t.Fatal("missing local call identity")
	}
	b, err := json.Marshal(r.Messages)
	if err != nil {
		t.Fatal(err)
	}
	var restored []agent.Message
	if err = json.Unmarshal(b, &restored); err != nil {
		t.Fatal(err)
	}
	r, err = a.Run(context.Background(), agent.Request{Prompt: "Continue", History: restored})
	if err != nil || r.Text != "Done" || requests.Load() != 3 || calls.Load() != 2 {
		t.Fatalf("continuation err=%v requests=%d", err, requests.Load())
	}
}

func TestIncompleteUnsupportedAndBounds(t *testing.T) {
	c := newClient(t, config("https://example.invalid"))
	for _, tc := range []struct {
		name, body string
		want       error
	}{
		{"eof", callFrame, ErrIncomplete},
		{"max_tokens", strings.Replace(stopFrame, "STOP", "MAX_TOKENS", 1), ErrIncomplete},
		{"continuation", `{"candidates":[{"finishReason":"CONTINUATION","continuationToken":"AQIDBA=="}]}`, ErrUnsupported},
		{"thought", `{"candidates":[{"content":{"parts":[{"text":"fixture","thought":true}]},"finishReason":"STOP"}]}`, ErrUnsupported},
		{"hosted", `{"candidates":[{"content":{"parts":[{"executableCode":{"code":"fixture"}}]},"finishReason":"STOP"}]}`, ErrUnsupported},
		{"unsigned", `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"add","args":{}}}]},"finishReason":"STOP"}]}`, ErrUnsupported},
		{"duplicate", strings.Replace(callFrame, `{"name":"add","args":{"n":-1}}`, `{"id":"provider-call","name":"add","args":{"n":-1}}`, 1), ErrProtocol},
		{"bad_usage", strings.Replace(stopFrame, `"promptTokenCount":10`, `"promptTokenCount":-1`, 1), ErrProtocol},
		{"oversized", strings.Repeat("x", maxEventBytes), ErrLimit},
		{"remote", `{"error":{"message":"private-fixture"}}`, ErrRemote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			send(&b, tc.body)
			r, err := c.readStream(context.Background(), strings.NewReader(b.String()), nil)
			if !errors.Is(err, tc.want) || len(r.ToolCalls) > 0 || r.Native != nil || strings.Contains(fmt.Sprint(err), "private-fixture") {
				t.Fatalf("err=%v want=%v", err, tc.want)
			}
		})
	}
	var b strings.Builder
	send(&b, callFrame, stopFrame, `{"error":{"message":"late fixture"}}`)
	if r, err := c.readStream(context.Background(), strings.NewReader(b.String()), nil); !errors.Is(err, ErrRemote) || len(r.ToolCalls) > 0 {
		t.Fatal("late error exposed calls")
	}
}
func TestExplicitLegacyUnsignedOptIn(t *testing.T) {
	cfg := config("https://example.invalid")
	cfg.AllowUnsignedToolCalls = true
	c := newClient(t, cfg)
	var b strings.Builder
	send(&b, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"add","args":{}}}]},"finishReason":"STOP"}]}`)
	r, err := c.readStream(context.Background(), strings.NewReader(b.String()), nil)
	if err != nil || len(r.ToolCalls) != 1 || r.Native == nil {
		t.Fatal(err)
	}
}
func TestForeignOrChangedHistoryBeforeHTTP(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); http.Error(w, "unexpected", 400) }))
	defer s.Close()
	c := newClient(t, config(s.URL))
	var b strings.Builder
	send(&b, finalFrame)
	r, err := c.readStream(context.Background(), strings.NewReader(b.String()), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*agent.Message, *nativePayload){
		func(m *agent.Message, p *nativePayload) { m.Text = "changed" },
		func(m *agent.Message, p *nativePayload) { p.Context.Scope = "other" },
		func(m *agent.Message, p *nativePayload) { p.Context.Model = "other" },
		func(m *agent.Message, p *nativePayload) { p.Context.Endpoint = "https://other.invalid/v1" },
		func(m *agent.Message, p *nativePayload) { m.Native.Format = "other" },
	} {
		m := agent.Message{Role: agent.RoleAssistant, Text: r.Text, Native: &agent.NativeHistory{Format: r.Native.Format}}
		var p nativePayload
		if err = json.Unmarshal(r.Native.Data, &p); err != nil {
			t.Fatal(err)
		}
		change(&m, &p)
		m.Native.Data, _ = json.Marshal(p)
		_, err = c.Complete(context.Background(), agent.ModelRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "one"}, m, {Role: agent.RoleUser, Text: "two"}}}, nil)
		if err == nil {
			t.Fatal("invalid context accepted")
		}
	}
	if requests.Load() != 0 {
		t.Fatal("invalid history sent")
	}
}
func TestHTTPErrorAndCancellation(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(429)
		fmt.Fprint(w, "private-fixture")
	}))
	defer s.Close()
	c := newClient(t, config(s.URL))
	req := agent.ModelRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "test"}}}
	_, err := c.Complete(context.Background(), req, nil)
	var he *HTTPError
	if !errors.As(err, &he) || he.StatusCode != 429 || requests.Load() != 1 || strings.Contains(err.Error(), "private-fixture") {
		t.Fatal(err)
	}
	var b strings.Builder
	send(&b, finalFrame)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err = c.readStream(ctx, strings.NewReader(b.String()), func(string) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	want := errors.New("stop observer")
	_, err = c.readStream(context.Background(), strings.NewReader(b.String()), func(string) error { return want })
	if !errors.Is(err, want) {
		t.Fatal(err)
	}
}
