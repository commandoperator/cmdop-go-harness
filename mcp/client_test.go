package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agent "github.com/commandoperator/cmdop-go-harness"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const exactInteger = "9007199254740993"
const fixtureSchema = "{\"type\":\"object\",\"properties\":{\"n\":{\"type\":\"integer\",\"maximum\":9007199254740993}},\"required\":[\"n\"],\"additionalProperties\":false}"

func bind(name, remote, schema string) Binding {
	return Binding{RemoteName: remote, Spec: agent.ToolSpec{Name: name, Description: "Reviewed fixture", InputSchema: json.RawMessage(schema)}}
}

type modelFunc func(context.Context, agent.ModelRequest, func(string) error) (agent.ModelResponse, error)

func (f modelFunc) Complete(ctx context.Context, r agent.ModelRequest, e func(string) error) (agent.ModelResponse, error) {
	return f(ctx, r, e)
}

type countedStream struct {
	net.Conn
	closes atomic.Int32
}

func (s *countedStream) Close() error { s.closes.Add(1); return s.Conn.Close() }

func fixture(t *testing.T, s *sdk.Server, cfg Config) (*Client, *countedStream) {
	t.Helper()
	a, b := net.Pipe()
	stream := &countedStream{Conn: b}
	t.Cleanup(func() { a.Close(); b.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ss, err := s.Connect(ctx, &sdk.IOTransport{Reader: a, Writer: a, MaxLineLength: maxFrame}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	c, err := ConnectIO(ctx, stream, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, stream
}

func TestReviewedBindingAndExactArguments(t *testing.T) {
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		t.Run(version, func(t *testing.T) {
			s := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
			var exact, unapproved atomic.Int32
			s.AddTool(&sdk.Tool{Name: "remote.exact", Description: "untrusted-server-description", InputSchema: json.RawMessage(fixtureSchema)}, func(_ context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				exact.Add(1)
				if !strings.Contains(string(r.Params.Arguments), exactInteger) {
					t.Error("argument was rounded")
				}
				return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: exactInteger}, &sdk.TextContent{Text: "second", Meta: sdk.Meta{"secret": "private-fixture"}}}}, nil
			})
			s.AddTool(&sdk.Tool{Name: "unapproved", InputSchema: json.RawMessage("{\"type\":\"object\"}")}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				unapproved.Add(1)
				return &sdk.CallToolResult{}, nil
			})
			cfg := Config{ProtocolVersion: version, Bindings: []Binding{bind("approved", "remote.exact", fixtureSchema)}}
			c, stream := fixture(t, s, cfg)
			// Config and returned slice may be changed by caller after construction.
			cfg.Bindings[0].Spec.InputSchema[0] = '!'
			cfg.Bindings[0].RemoteName = "unapproved"
			tools := c.Tools()
			tools[0] = agent.Tool{}
			step := 0
			a, err := agent.New(agent.Config{Tools: c.Tools(), Model: modelFunc(func(_ context.Context, r agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
				step++
				if len(r.Tools) != 1 || r.Tools[0].Name != "approved" || r.Tools[0].Description != "Reviewed fixture" || !strings.Contains(string(r.Tools[0].InputSchema), exactInteger) {
					t.Fatal("unreviewed tool spec")
				}
				switch step {
				case 1:
					return agent.ModelResponse{ToolCalls: []agent.ToolCall{
						{ID: "1", Name: "approved", Arguments: "{\"n\":9007199254740994}"},
						{ID: "2", Name: "approved", Arguments: "{\"n\":" + exactInteger + "}"},
						{ID: "3", Name: "unapproved", Arguments: "{}"},
					}}, nil
				case 2:
					if len(r.Messages) != 5 {
						t.Fatal("unexpected history", len(r.Messages))
					}
					first, good, last := r.Messages[2], r.Messages[3], r.Messages[4]
					if !first.ToolError || good.ToolError || !last.ToolError || strings.Contains(good.Text, "private-fixture") {
						t.Fatal("invalid tool outcomes")
					}
					var result TextResult
					if err := json.Unmarshal([]byte(good.Text), &result); err != nil || len(result.Text) != 2 || result.Text[0] != exactInteger || result.Text[1] != "second" {
						t.Fatal("result mismatch", err)
					}
					return agent.ModelResponse{Text: "done"}, nil
				default:
					t.Fatal("unexpected step")
					return agent.ModelResponse{}, nil
				}
			})})
			if err != nil {
				t.Fatal(err)
			}
			r, err := a.Run(context.Background(), agent.Request{Prompt: "fixture"})
			if err != nil || r.Text != "done" || exact.Load() != 1 || unapproved.Load() != 0 {
				t.Fatalf("calls=%d unapproved=%d err=%v", exact.Load(), unapproved.Load(), err)
			}
			if err = c.Close(); err != nil {
				t.Fatal(err)
			}
			if err = c.Close(); err != nil || stream.closes.Load() != 1 || c.Tools() != nil {
				t.Fatal("close ownership", err, stream.closes.Load())
			}
			if _, err = c.call(context.Background(), "remote.exact", json.RawMessage("{}")); !errors.Is(err, ErrClosed) {
				t.Fatal(err)
			}
		})
	}
}

func TestRemoteModesAndBounds(t *testing.T) {
	s := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	var inputCalls atomic.Int32
	results := map[string]func() (*sdk.CallToolResult, error){
		"error": func() (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "private-fixture"}}}, nil
		},
		"structured": func() (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{StructuredContent: json.RawMessage("{\"n\":" + exactInteger + "}"), Content: []sdk.Content{&sdk.TextContent{Text: "fixture"}}}, nil
		},
		"image": func() (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.ImageContent{Data: []byte{1}, MIMEType: "image/png"}}}, nil
		},
		"huge": func() (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: strings.Repeat("x", maxTextBytes+1)}}}, nil
		},
		"encoded": func() (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: strings.Repeat("<", maxTextBytes)}}}, nil
		},
		"many": func() (*sdk.CallToolResult, error) {
			r := &sdk.CallToolResult{}
			for range maxTextBlocks + 1 {
				r.Content = append(r.Content, &sdk.TextContent{Text: "x"})
			}
			return r, nil
		},
		"input": func() (*sdk.CallToolResult, error) {
			inputCalls.Add(1)
			return &sdk.CallToolResult{InputRequests: sdk.InputRequestMap{}, RequestState: "private-state"}, nil
		},
		"empty": func() (*sdk.CallToolResult, error) { return &sdk.CallToolResult{Content: []sdk.Content{}}, nil },
	}
	cfg := Config{ProtocolVersion: "2026-07-28"}
	for name, fn := range results {
		s.AddTool(&sdk.Tool{Name: name, InputSchema: json.RawMessage("{\"type\":\"object\"}")}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) { return fn() })
		cfg.Bindings = append(cfg.Bindings, bind(name, name, "{\"type\":\"object\"}"))
	}
	c, _ := fixture(t, s, cfg)
	for name, want := range map[string]error{"error": ErrRemote, "structured": ErrUnsupported, "image": ErrUnsupported, "huge": ErrLimit, "encoded": ErrLimit, "many": ErrLimit, "input": ErrUnsupported} {
		r, err := c.call(context.Background(), name, json.RawMessage("{}"))
		if !errors.Is(err, want) || len(r.Text) != 0 || strings.Contains(err.Error(), "private") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if inputCalls.Load() != 1 {
		t.Fatal("automatic input retry", inputCalls.Load())
	}
	r, err := c.call(context.Background(), "empty", json.RawMessage("{}"))
	if err != nil || r.Text == nil || len(r.Text) != 0 {
		t.Fatal(r, err)
	}
	var unknown sdk.CallToolResult
	if err = json.Unmarshal([]byte("{\"resultType\":\"future\",\"content\":[]}"), &unknown); err != nil {
		t.Fatal(err)
	}
	if _, err = textResult(&unknown); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
}

func TestCancellationAndOversizedWire(t *testing.T) {
	s := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	entered := make(chan struct{}, 1)
	stopped := make(chan struct{}, 1)
	s.AddTool(&sdk.Tool{Name: "slow", InputSchema: json.RawMessage("{\"type\":\"object\"}")}, func(ctx context.Context, _ *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		entered <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return nil, ctx.Err()
	})
	s.AddTool(&sdk.Tool{Name: "huge", InputSchema: json.RawMessage("{\"type\":\"object\"}")}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: strings.Repeat("x", maxFrame+1)}}}, nil
	})
	c, _ := fixture(t, s, Config{ProtocolVersion: "2026-07-28", Bindings: []Binding{bind("slow", "slow", "{\"type\":\"object\"}"), bind("huge", "huge", "{\"type\":\"object\"}")}, CallTimeout: time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	callCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { _, err := c.call(callCtx, "slow", json.RawMessage("{}")); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stop()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("server handler not canceled")
	}
	// SDK's transport cap prevents decoding a result larger than one frame.
	if _, err := c.call(ctx, "huge", json.RawMessage("{}")); err == nil {
		t.Fatal("oversized frame accepted")
	}
}

func TestInvalidConfigRetainsStreamOwnership(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	stream := &countedStream{Conn: b}
	good := Config{ProtocolVersion: "2025-11-25", Bindings: []Binding{bind("a", "a", "{\"type\":\"object\"}")}}
	for _, cfg := range []Config{
		{},
		{ProtocolVersion: "unknown", Bindings: good.Bindings},
		{ProtocolVersion: good.ProtocolVersion, Bindings: good.Bindings, CallTimeout: -time.Second},
		{ProtocolVersion: good.ProtocolVersion, Bindings: good.Bindings, ConnectTimeout: 3 * time.Minute},
		{ProtocolVersion: good.ProtocolVersion, Bindings: []Binding{bind("a", "bad name", "{\"type\":\"object\"}")}},
		{ProtocolVersion: good.ProtocolVersion, Bindings: []Binding{bind("a", "a", "{\"type\":\"string\"}")}},
		{ProtocolVersion: good.ProtocolVersion, Bindings: append(append([]Binding{}, good.Bindings...), good.Bindings...)},
	} {
		if _, err := ConnectIO(context.Background(), stream, cfg); !errors.Is(err, ErrConfig) {
			t.Fatal(err)
		}
	}
	var nilConn *countedStream
	if _, err := ConnectIO(context.Background(), nilConn, good); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ConnectIO(ctx, stream, good); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if stream.closes.Load() != 0 {
		t.Fatal("invalid config closed stream")
	}
}
