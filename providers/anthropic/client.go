// Package anthropic implements the text and client-tool subset of the
// Anthropic streaming Messages API.
package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/internal/providerio"
)

const (
	maxWireBytes  = 16 << 20
	maxErrorBytes = providerio.MaxErrorBytes
)

var (
	ErrProtocol    = errors.New("anthropic: invalid protocol message")
	ErrIncomplete  = errors.New("anthropic: incomplete model response")
	ErrRemote      = errors.New("anthropic: provider reported an error")
	ErrLimit       = errors.New("anthropic: protocol size limit exceeded")
	ErrTransport   = errors.New("anthropic: transport failed")
	ErrUnsupported = errors.New("anthropic: unsupported response mode")
)

// HTTPError reports a status without including the remote response body.
type HTTPError struct{ StatusCode int }

func (e *HTTPError) Error() string { return fmt.Sprintf("anthropic: HTTP status %d", e.StatusCode) }

// Config supplies an explicit API prefix (e.g. https://api.anthropic.com/v1),
// model, credentials and output budget. Credential discovery is disabled.
type Config struct {
	BaseURL    string
	Model      string
	APIKey     string
	MaxTokens  int
	HTTPClient *http.Client
}

type Client struct {
	model     string
	maxTokens int
	http      *http.Client
	sdk       sdk.Client
}

var _ agent.Model = (*Client)(nil)

// New configures a client without performing network I/O. A supplied HTTP
// client is shallow-copied; its transport remains trusted caller code.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u == nil || u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return nil, errors.New("anthropic: invalid base URL")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (strings.EqualFold(u.Hostname(), "localhost") || (ip != nil && ip.IsLoopback()))) {
		return nil, errors.New("anthropic: HTTPS required except on loopback")
	}
	if strings.TrimSpace(cfg.Model) == "" || strings.TrimSpace(cfg.APIKey) == "" || strings.ContainsAny(cfg.APIKey, "\r\n") || cfg.MaxTokens <= 0 {
		return nil, errors.New("anthropic: model, API key and positive max tokens required")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	h := http.Client{}
	if cfg.HTTPClient != nil {
		h = *cfg.HTTPClient
	}
	if h.Timeout == 0 {
		h.Timeout = 120 * time.Second
	}
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// Keep the adapter's existing 2023-06-01 wire contract. The SDK v2
	// default API version and auth header differ; migrate those together with
	// native history in a separate, tested change.
	client := sdk.NewClient(
		option.WithoutEnvironmentDefaults(),
		option.WithBaseURL(u.String()),
		option.WithHeader("x-api-key", cfg.APIKey),
		option.WithHeader("anthropic-version", "2023-06-01"),
		option.WithHeader("Accept", "text/event-stream"),
		option.WithMaxRetries(0),
		option.WithoutOpenTelemetry(),
		option.WithOpenTelemetryPropagation(false),
	)
	return &Client{model: cfg.Model, maxTokens: cfg.MaxTokens, http: &h, sdk: client}, nil
}

// Complete performs one streaming model call. Only fully completed responses
// can yield executable tool calls.
func (c *Client) Complete(ctx context.Context, req agent.ModelRequest, emit func(string) error) (agent.ModelResponse, error) {
	if err := ctx.Err(); err != nil {
		return agent.ModelResponse{}, err
	}
	wire, err := makeRequest(c.model, c.maxTokens, req)
	if err != nil {
		return agent.ModelResponse{}, err
	}
	body, err := json.Marshal(wire)
	if err != nil {
		return agent.ModelResponse{}, ErrProtocol
	}
	if len(body) > maxWireBytes {
		return agent.ModelResponse{}, ErrLimit
	}
	// SDK owns request construction and transport. Per-call observation keeps
	// status/cleanup independent from SDK error-body parsing.
	doer := &providerio.Guard{Client: c.http}
	defer doer.Close()
	var resp *http.Response
	err = c.sdk.Execute(ctx, http.MethodPost, "messages", body, &resp, option.WithHTTPClient(doer))
	if ctx.Err() != nil {
		return agent.ModelResponse{}, ctx.Err()
	}
	if status := doer.Status(); status != 0 && (status < 200 || status >= 300) {
		return agent.ModelResponse{}, &HTTPError{StatusCode: status}
	}
	if err != nil || resp == nil || resp.Body == nil {
		return agent.ModelResponse{}, ErrTransport
	}
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mt != "text/event-stream" {
		return agent.ModelResponse{}, ErrProtocol
	}
	return readStream(ctx, resp.Body, emit)
}
