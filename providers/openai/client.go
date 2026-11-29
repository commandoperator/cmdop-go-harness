// Package openai implements the text and function-tool subset of the
// OpenAI-compatible streaming Chat Completions protocol.
package openai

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

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/internal/providerio"
	sdk "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

const maxWireBytes = 16 << 20

var (
	ErrProtocol    = errors.New("openai: invalid or unsupported streaming response")
	ErrIncomplete  = errors.New("openai: incomplete model response")
	ErrRemote      = errors.New("openai: provider reported an error")
	ErrLimit       = errors.New("openai: response exceeds protocol limits")
	ErrTransport   = errors.New("openai: request or stream transport failed")
	ErrUnsupported = errors.New("openai: model requires an unsupported response mode")
)

// HTTPError reports a non-success status without exposing the provider's body.
type HTTPError struct{ StatusCode int }

func (e *HTTPError) Error() string { return fmt.Sprintf("openai: HTTP status %d", e.StatusCode) }

// Config is explicit: no environment lookup or default remote destination.
// BaseURL includes the API prefix, such as https://api.openai.com/v1.
// HTTP is accepted only for loopback hosts. IncludeUsage requests the optional
// streaming usage extension; disable it for endpoints that do not implement it.
type Config struct {
	BaseURL      string
	Model        string
	APIKey       string
	HTTPClient   *http.Client
	IncludeUsage bool
}

// Client is immutable after construction and supports concurrent completions
// provided its supplied HTTP transport supports concurrent use.
type Client struct {
	model        string
	sdk          sdk.Client
	http         *http.Client
	includeUsage bool
}

var _ agent.Model = (*Client)(nil)

// New configures one provider endpoint. Redirects and automatic retries are
// deliberately not enabled. A supplied HTTP client is shallow-copied.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u == nil || u.Hostname() == "" || u.Opaque != "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		u.RawPath != "" {
		return nil, errors.New("openai: invalid base URL")
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if u.Scheme != "https" && !(u.Scheme == "http" && (strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback()))) {
		return nil, errors.New("openai: HTTPS required except on loopback")
	}
	if strings.TrimSpace(cfg.Model) == "" || strings.ContainsAny(cfg.APIKey, "\r\n") {
		return nil, errors.New("openai: invalid model or API key")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	client := http.Client{}
	if cfg.HTTPClient != nil {
		client = *cfg.HTTPClient
	}
	if client.Timeout == 0 {
		client.Timeout = 120 * time.Second
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// The pinned SDK's NewClient reads environment credentials and custom
	// headers; its environment-disable option is internal. Execute supports
	// explicitly configured public Options without those defaults. Only
	// the raw Execute API is used, not zero-value endpoint services.
	opts := []option.RequestOption{
		option.WithBaseURL(u.String()),
		option.WithHeader("Accept", "text/event-stream"),
		option.WithMaxRetries(0),
	}
	if cfg.APIKey != "" {
		opts = append(opts, option.WithAPIKey(cfg.APIKey))
	}
	return &Client{model: cfg.Model, sdk: sdk.Client{Options: opts}, http: &client, includeUsage: cfg.IncludeUsage}, nil
}

// Complete sends one request and assembles a complete response from SSE events.
// No partial tool calls are returned as executable results after failure.
func (c *Client) Complete(ctx context.Context, req agent.ModelRequest, emit func(string) error) (agent.ModelResponse, error) {
	if err := ctx.Err(); err != nil {
		return agent.ModelResponse{}, err
	}
	for _, m := range req.Messages {
		if m.Native != nil {
			return agent.ModelResponse{}, ErrUnsupported
		}
	}
	wire := makeRequest(c.model, c.includeUsage, req)
	body, err := json.Marshal(wire)
	if err != nil {
		return agent.ModelResponse{}, ErrProtocol
	}
	return c.withStream(ctx, "chat/completions", body, func(resp *http.Response) (agent.ModelResponse, error) {
		return readStream(ctx, resp.Body, len(req.Tools) > 0, emit)
	})
}

// withStream is the common bounded HTTP transport for both OpenAI APIs.
func (c *Client) withStream(ctx context.Context, path string, body []byte, consume func(*http.Response) (agent.ModelResponse, error)) (agent.ModelResponse, error) {
	if err := ctx.Err(); err != nil {
		return agent.ModelResponse{}, err
	}
	if len(body) > maxWireBytes {
		return agent.ModelResponse{}, ErrLimit
	}
	guard := &providerio.Guard{Client: c.http}
	defer guard.Close()
	var resp *http.Response
	err := c.sdk.Execute(ctx, http.MethodPost, path, body, &resp, option.WithHTTPClient(guard))
	if ctx.Err() != nil {
		return agent.ModelResponse{}, ctx.Err()
	}
	if status := guard.Status(); status != 0 && (status < 200 || status >= 300) {
		return agent.ModelResponse{}, &HTTPError{StatusCode: status}
	}
	if err != nil || resp == nil || resp.Body == nil {
		return agent.ModelResponse{}, ErrTransport
	}
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType != "text/event-stream" {
		return agent.ModelResponse{}, ErrProtocol
	}
	return consume(resp)
}
