// Package mcp adapts explicitly reviewed MCP tools to the local agent runtime.
// It uses the official SDK over explicit HTTP or caller-supplied streams and does not discover
// credentials, launch processes, or grant permissions from server metadata.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"regexp"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	agent "github.com/commandoperator/cmdop-go-harness"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	maxBindings      = 32
	maxFrame         = 1 << 20
	maxTextBytes     = 32 << 10
	maxTextBlocks    = 64
	maxEncodedResult = 64 << 10
)

var (
	ErrConfig      = errors.New("mcp: invalid client configuration")
	ErrConnect     = errors.New("mcp: connection failed")
	ErrProtocol    = errors.New("mcp: incompatible protocol or server capabilities")
	ErrClosed      = errors.New("mcp: client closed")
	ErrRemote      = errors.New("mcp: remote tool failed")
	ErrUnsupported = errors.New("mcp: unsupported tool result")
	ErrLimit       = errors.New("mcp: tool result exceeds limit")
	remoteName     = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
)

// Binding is a caller-reviewed tool specification and the exact remote name.
// Server annotations and discovered schemas do not confer permission.
type Binding struct {
	RemoteName string
	Spec       agent.ToolSpec
}

type Config struct {
	// ProtocolVersion must be 2025-11-25 or 2026-07-28. A different
	// negotiated version is rejected.
	ProtocolVersion string
	Bindings        []Binding
	// Zero selects the defaults (15 seconds for connect, 30 for each call).
	// Positive values must not exceed two minutes.
	ConnectTimeout time.Duration
	CallTimeout    time.Duration
}

// Client owns the initialized SDK connection and its approved tool set.
// Close it after all runs finish. Tools must not be used after Close.
type Client struct {
	session     *sdk.ClientSession
	tools       []agent.Tool
	callTimeout time.Duration
	closed      atomic.Bool
	closeOnce   sync.Once
	closeErr    error
}

// SDK IOTransport closes reader and writer separately. A shared duplex
// stream must be closed once even when both sides have the same owner.
type sharedStream struct {
	io.ReadWriteCloser
	once sync.Once
	err  error
}

func (s *sharedStream) Close() error {
	s.once.Do(func() { s.err = s.ReadWriteCloser.Close() })
	return s.err
}

func nilStream(s io.ReadWriteCloser) bool {
	if s == nil {
		return true
	}
	v := reflect.ValueOf(s)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}

func timeout(v, d time.Duration) (time.Duration, bool) {
	if v == 0 {
		return d, true
	}
	return v, v > 0 && v <= 2*time.Minute
}

// ConnectIO connects through an already-open, trusted duplex stream.
// The caller retains ownership on configuration failure. Once the SDK
// connection attempt begins, this function owns the stream, including on
// failure. Closing the stream must unblock reads and writes. Context limits
// are cooperative; the transport is not a sandbox for remote effects.
func ConnectIO(ctx context.Context, stream io.ReadWriteCloser, cfg Config) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if nilStream(stream) {
		return nil, ErrConfig
	}
	c, connectTimeout, err := prepareClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	owned := &sharedStream{ReadWriteCloser: stream}
	c, err = connectClient(ctx, c, &sdk.IOTransport{Reader: owned, Writer: owned, MaxLineLength: maxFrame}, cfg.ProtocolVersion, connectTimeout)
	if err != nil {
		_ = owned.Close()
	}
	return c, err
}

func supportedVersion(version string) bool {
	return version == "2025-11-25" || version == "2026-07-28"
}

func prepareClient(ctx context.Context, cfg Config) (*Client, time.Duration, error) {
	if !supportedVersion(cfg.ProtocolVersion) || len(cfg.Bindings) == 0 || len(cfg.Bindings) > maxBindings {
		return nil, 0, ErrConfig
	}
	connectTimeout, ok := timeout(cfg.ConnectTimeout, 15*time.Second)
	if !ok {
		return nil, 0, ErrConfig
	}
	callTimeout, ok := timeout(cfg.CallTimeout, 30*time.Second)
	if !ok {
		return nil, 0, ErrConfig
	}
	c := &Client{callTimeout: callTimeout}
	names := map[string]bool{}
	for _, b := range cfg.Bindings {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if !remoteName.MatchString(b.RemoteName) || names[b.Spec.Name] || len(b.Spec.Description) > 2048 || !utf8.ValidString(b.Spec.Description) {
			return nil, 0, ErrConfig
		}
		names[b.Spec.Name] = true
		name := b.RemoteName
		t, err := agent.NewTool(b.Spec, func(ctx context.Context, args json.RawMessage) (TextResult, error) {
			return c.call(ctx, name, args)
		})
		if err != nil {
			return nil, 0, ErrConfig
		}
		c.tools = append(c.tools, t)
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	return c, connectTimeout, nil
}

func connectClient(ctx context.Context, c *Client, transport sdk.Transport, version string, connectTimeout time.Duration) (*Client, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	cs, err := connectSession(ctx, transport, version)
	if err != nil {
		return nil, err
	}
	c.session = cs
	return c, nil
}

func connectSession(ctx context.Context, transport sdk.Transport, version string) (*sdk.ClientSession, error) {
	s := sdk.NewClient(&sdk.Implementation{Name: "cmdop-go-harness", Version: "development"}, &sdk.ClientOptions{
		Logger:         slog.New(slog.DiscardHandler),
		Capabilities:   &sdk.ClientCapabilities{},
		MultiRoundTrip: &sdk.MultiRoundTripOptions{Disabled: true},
	})
	cs, err := s.Connect(ctx, transport, &sdk.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrConnect
	}
	init := cs.InitializeResult()
	if init == nil || init.ProtocolVersion != version || init.Capabilities == nil || init.Capabilities.Tools == nil {
		_ = cs.Close()
		return nil, ErrProtocol
	}
	if ctx.Err() != nil {
		_ = cs.Close()
		return nil, ctx.Err()
	}
	return cs, nil
}

// Tools returns a separate slice of the fixed, approved bindings.
func (c *Client) Tools() []agent.Tool {
	if c == nil || c.closed.Load() {
		return nil
	}
	return append([]agent.Tool(nil), c.tools...)
}

func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		if c.session != nil && c.session.Close() != nil {
			c.closeErr = ErrConnect
		}
	})
	return c.closeErr
}

// TextResult retains individual textual blocks in order. Remote metadata and
// annotations are not included. Text may contain sensitive or untrusted data.
type TextResult struct {
	Text []string `json:"text"`
}

func (c *Client) call(ctx context.Context, name string, args json.RawMessage) (TextResult, error) {
	if err := ctx.Err(); err != nil {
		return TextResult{}, err
	}
	if c == nil || c.closed.Load() || c.session == nil {
		return TextResult{}, ErrClosed
	}
	ctx, cancel := context.WithTimeout(ctx, c.callTimeout)
	defer cancel()
	res, err := c.session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
	if ctx.Err() != nil {
		return TextResult{}, ctx.Err()
	}
	if err != nil || res == nil {
		return TextResult{}, ErrRemote
	}
	return textResult(res)
}

func textResult(res *sdk.CallToolResult) (TextResult, error) {
	if res.IsError {
		return TextResult{}, ErrRemote
	}
	if res.NeedsInput() || res.InputRequests != nil || res.RequestState != "" || res.StructuredContent != nil {
		return TextResult{}, ErrUnsupported
	}
	if len(res.Content) > maxTextBlocks {
		return TextResult{}, ErrLimit
	}
	out := TextResult{Text: make([]string, 0, len(res.Content))}
	total := 0
	for _, block := range res.Content {
		t, ok := block.(*sdk.TextContent)
		if !ok || t == nil || !utf8.ValidString(t.Text) {
			return TextResult{}, ErrUnsupported
		}
		if len(t.Text) > maxTextBytes-total {
			return TextResult{}, ErrLimit
		}
		total += len(t.Text)
		out.Text = append(out.Text, t.Text)
	}
	// The SDK's result type is private; verify the exposed JSON representation
	// before accepting an unknown future result mode as success.
	b, err := json.Marshal(res)
	if err != nil {
		return TextResult{}, ErrUnsupported
	}
	var terminal struct {
		ResultType string `json:"resultType"`
	}
	if json.Unmarshal(b, &terminal) != nil || (terminal.ResultType != "" && terminal.ResultType != "complete") {
		return TextResult{}, ErrUnsupported
	}
	b, err = json.Marshal(out)
	if err != nil || len(b) > maxEncodedResult {
		return TextResult{}, ErrLimit
	}
	return out, nil
}

// Keep error responses generic through agent.NewTool. Never return server
// instructions, arbitrary backend errors or opaque state as ToolFailure.
