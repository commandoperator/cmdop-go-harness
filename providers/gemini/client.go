// Package gemini integrates the Gemini Developer API text/function subset
// using official Google GenAI SDK content types and bounded streaming I/O.
package gemini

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
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/internal/providerio"
)

const (
	maxWireBytes    = 16 << 20
	maxEventBytes   = 1 << 20
	maxNativeBytes  = 1 << 20
	maxHistoryBytes = 8 << 20
	maxArguments    = 64 << 10
	maxParts        = 256
	maxCalls        = 128
	nativeFormat    = "gemini.generate-content.parts.v1"
)

var (
	ErrProtocol    = errors.New("gemini: invalid protocol or history")
	ErrIncomplete  = errors.New("gemini: incomplete model response")
	ErrRemote      = errors.New("gemini: provider reported an error")
	ErrLimit       = errors.New("gemini: protocol resource limit exceeded")
	ErrTransport   = errors.New("gemini: transport failed")
	ErrUnsupported = errors.New("gemini: unsupported content or response mode")
	modelName      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	functionName   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)
)

type HTTPError struct{ StatusCode int }

func (e *HTTPError) Error() string { return fmt.Sprintf("gemini: HTTP status %d", e.StatusCode) }

// Config is explicit. BaseURL includes the API version (e.g. /v1beta).
// NativeHistoryScope is a non-secret caller label for one trusted model,
// account and conversation. It is not an ACL or an integrity mechanism.
type Config struct {
	BaseURL            string
	Model              string
	APIKey             string
	MaxOutputTokens    int32
	NativeHistoryScope string
	// AllowUnsignedToolCalls opts into older models that do not supply
	// thought signatures. By default the first function part needs one.
	AllowUnsignedToolCalls bool
	HTTPClient             *http.Client
}

type nativeContext struct {
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
	Scope    string `json:"scope"`
}

type Client struct {
	context       nativeContext
	key, endpoint string
	maxTokens     int32
	allowUnsigned bool
	http          *http.Client
}

var _ agent.Model = (*Client)(nil)
var _ agent.NativeHistoryModel = (*Client)(nil)

func (c *Client) NativeHistoryFormat() string { return nativeFormat }

// New uses no implicit environment credentials, default destinations,
// background execution, retries or remote conversation state.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u == nil || u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return nil, ErrProtocol
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (strings.EqualFold(u.Hostname(), "localhost") || (ip != nil && ip.IsLoopback()))) {
		return nil, ErrProtocol
	}
	scope := cfg.NativeHistoryScope
	if !modelName.MatchString(cfg.Model) || strings.TrimSpace(cfg.APIKey) == "" || strings.ContainsAny(cfg.APIKey, "\r\n") || cfg.MaxOutputTokens <= 0 ||
		scope == "" || len(scope) > 128 || strings.TrimSpace(scope) != scope || !utf8.ValidString(scope) || strings.IndexFunc(scope, unicode.IsControl) >= 0 {
		return nil, ErrProtocol
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path == "" {
		return nil, ErrProtocol
	}
	base := u.String()
	u.Path += "/models/" + cfg.Model + ":streamGenerateContent"
	u.RawQuery = "alt=sse"
	h := http.Client{}
	if cfg.HTTPClient != nil {
		h = *cfg.HTTPClient
	}
	if h.Timeout == 0 {
		h.Timeout = 120 * time.Second
	}
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{context: nativeContext{Endpoint: base, Model: cfg.Model, Scope: scope}, key: cfg.APIKey, endpoint: u.String(), maxTokens: cfg.MaxOutputTokens, allowUnsigned: cfg.AllowUnsignedToolCalls, http: &h}, nil
}

func (c *Client) Complete(ctx context.Context, req agent.ModelRequest, emit func(string) error) (agent.ModelResponse, error) {
	if err := ctx.Err(); err != nil {
		return agent.ModelResponse{}, err
	}
	wire, err := c.request(req)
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
	r.Header.Set("x-goog-api-key", c.key)
	guard := &providerio.Guard{Client: c.http}
	defer guard.Close()
	resp, err := guard.Do(r)
	if ctx.Err() != nil {
		return agent.ModelResponse{}, ctx.Err()
	}
	if err != nil || resp == nil || resp.Body == nil {
		return agent.ModelResponse{}, ErrTransport
	}
	if status := guard.Status(); status < 200 || status >= 300 {
		return agent.ModelResponse{}, &HTTPError{StatusCode: status}
	}
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mt != "text/event-stream" {
		return agent.ModelResponse{}, ErrProtocol
	}
	return c.readStream(ctx, resp.Body, emit)
}
