// Package anthropic implements the text and client-tool subset of the
// Anthropic streaming Messages API.
package anthropic

import (
	"bytes"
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

	agent "github.com/commandoperator/cmdop-go-agent"
)

const maxWireBytes = 16 << 20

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
// model, credentials and output budget. No environment lookup occurs.
type Config struct {
	BaseURL    string
	Model      string
	APIKey     string
	MaxTokens  int
	HTTPClient *http.Client
}

type Client struct {
	endpoint, model, key string
	maxTokens            int
	http                 *http.Client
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
	u.Path = strings.TrimRight(u.Path, "/") + "/messages"
	h := http.Client{}
	if cfg.HTTPClient != nil {
		h = *cfg.HTTPClient
	}
	if h.Timeout == 0 {
		h.Timeout = 120 * time.Second
	}
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{endpoint: u.String(), model: cfg.Model, key: cfg.APIKey, maxTokens: cfg.MaxTokens, http: &h}, nil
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
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return agent.ModelResponse{}, ErrProtocol
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "text/event-stream")
	r.Header.Set("x-api-key", c.key)
	r.Header.Set("anthropic-version", "2023-06-01")
	resp, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return agent.ModelResponse{}, ctx.Err()
		}
		return agent.ModelResponse{}, ErrTransport
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return agent.ModelResponse{}, &HTTPError{StatusCode: resp.StatusCode}
	}
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mt != "text/event-stream" {
		return agent.ModelResponse{}, ErrProtocol
	}
	return readStream(ctx, resp.Body, emit)
}
