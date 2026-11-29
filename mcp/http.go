package mcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

var bearerPattern = regexp.MustCompile("^[A-Za-z0-9._~+/-]+={0,}$")

// HTTPConfig specifies a caller-trusted MCP endpoint and optional credentials.
// HTTPS is required except for unauthenticated literal loopback HTTP.
type HTTPConfig struct {
	Endpoint    string
	BearerToken string
	// RootCAs optionally replaces the system trust roots with a copied pool.
	// Certificate and hostname verification are always enabled.
	RootCAs *x509.CertPool
}

// ConnectHTTP uses the official SDK's Streamable HTTP request/response subset.
// Responses must terminate within the request deadline and fit in maxFrame.
// No standalone SSE, redirect, OAuth discovery, proxy or automatic reconnect.
// The caller chooses the trusted endpoint; this is not SSRF or remote isolation.
func ConnectHTTP(ctx context.Context, h HTTPConfig, cfg Config) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	t, err := newHTTPTransport(h)
	if err != nil {
		return nil, err
	}
	c, connectTimeout, err := prepareClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return connectClient(ctx, c, t, cfg.ProtocolVersion, connectTimeout)
}

func newHTTPTransport(h HTTPConfig) (*sdk.StreamableClientTransport, error) {
	u, err := url.Parse(h.Endpoint)
	if err != nil || len(h.Endpoint) > 2048 || u.Hostname() == "" || u.User != nil || strings.Contains(h.Endpoint, "#") || u.RawQuery != "" || u.ForceQuery || u.Opaque != "" || strings.ContainsAny(h.Endpoint, "\r\n\t") {
		return nil, ErrConfig
	}
	if u.Scheme != "https" {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "http" || ip == nil || !ip.IsLoopback() || h.BearerToken != "" || h.RootCAs != nil {
			return nil, ErrConfig
		}
	}
	if len(h.BearerToken) > 4096 || (h.BearerToken != "" && !bearerPattern.MatchString(h.BearerToken)) {
		return nil, ErrConfig
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if h.RootCAs != nil {
		tlsCfg.RootCAs = h.RootCAs.Clone()
	}
	base := &http.Transport{
		Proxy:                  nil,
		TLSClientConfig:        tlsCfg,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 32 << 10,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  30 * time.Second,
		DialContext:            (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
	}
	client := &http.Client{
		Transport:     &httpGuard{base: base, endpoint: u.String(), token: h.BearerToken},
		Timeout:       2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &sdk.StreamableClientTransport{
		Endpoint: u.String(), HTTPClient: client, DisableStandaloneSSE: true, MaxRetries: -1, MaxEventSize: maxFrame,
	}, nil
}

type httpGuard struct {
	base            http.RoundTripper
	endpoint, token string
}

func (g *httpGuard) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() != g.endpoint || (r.Method != "POST" && r.Method != "DELETE") || (r.Method == "POST" && (r.ContentLength <= 0 || r.ContentLength > maxFrame)) {
		return nil, ErrConfig
	}
	req := r.Clone(r.Context())
	req.GetBody = nil
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	resp, err := g.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.ContentLength > maxFrame {
		return nil, ErrLimit
	}
	if enc := resp.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
		return nil, ErrUnsupported
	}
	// Buffer a finite response before the SDK can accept a terminal event.
	// Unlike a streaming LimitReader this rejects an oversized trailing body too.
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxFrame+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxFrame {
		return nil, ErrLimit
	}
	resp.Body = io.NopCloser(bytes.NewReader(b))
	resp.ContentLength = int64(len(b))
	return resp, nil
}
