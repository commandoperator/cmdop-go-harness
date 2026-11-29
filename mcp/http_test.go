package mcp

import (
	"bytes"
	"context"
	"crypto/x509"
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

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func httpFixtureConfig(version string) Config {
	return Config{ProtocolVersion: version, Bindings: []Binding{bind("approved", "echo", fixtureSchema)}, ConnectTimeout: 3 * time.Second, CallTimeout: 3 * time.Second}
}

func TestHTTPReviewedBindings(t *testing.T) {
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		for _, jsonMode := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/json=%t", version, jsonMode), func(t *testing.T) {
				s := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
				var calls, gets, deletes atomic.Int32
				s.AddTool(&sdk.Tool{Name: "echo", Description: "remote description", InputSchema: json.RawMessage(fixtureSchema)}, func(_ context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
					calls.Add(1)
					if !strings.Contains(string(r.Params.Arguments), exactInteger) {
						t.Error("rounded arguments")
					}
					return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: exactInteger}}}, nil
				})
				h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, &sdk.StreamableHTTPOptions{JSONResponse: jsonMode, Stateless: version == "2026-07-28"})
				srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Authorization") != "Bearer fixture-token" {
						t.Error("missing reviewed auth")
					}
					if r.Method == "GET" {
						gets.Add(1)
					}
					if r.Method == "DELETE" {
						deletes.Add(1)
					}
					h.ServeHTTP(w, r)
				}))
				defer srv.Close()
				roots := x509.NewCertPool()
				roots.AddCert(srv.Certificate())
				c, err := ConnectHTTP(context.Background(), HTTPConfig{Endpoint: srv.URL, BearerToken: "fixture-token", RootCAs: roots}, httpFixtureConfig(version))
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				if len(c.Tools()) != 1 {
					t.Fatal("unexpected tool bindings")
				}
				res, err := c.call(context.Background(), "echo", json.RawMessage("{\"n\":"+exactInteger+"}"))
				if err != nil || len(res.Text) != 1 || res.Text[0] != exactInteger || calls.Load() != 1 || gets.Load() != 0 {
					t.Fatalf("res=%v err=%v calls=%d gets=%d", res, err, calls.Load(), gets.Load())
				}
				if err = c.Close(); err != nil {
					t.Fatal(err)
				}
				if deletes.Load() > 1 {
					t.Fatal("duplicate close")
				}
			})
		}
	}
}

func TestHTTPConfigAndTLS(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	for _, h := range []HTTPConfig{
		{}, {Endpoint: "http://example.invalid"}, {Endpoint: "http://localhost"},
		{Endpoint: "http://127.0.0.1", BearerToken: "fixture-token"},
		{Endpoint: "https://user:pass@example.invalid"},
		{Endpoint: "https://example.invalid?q=1"},
		{Endpoint: "https://example.invalid#"},
		{Endpoint: "https://example.invalid", BearerToken: "bad\nheader"},
	} {
		if _, err := ConnectHTTP(context.Background(), h, httpFixtureConfig("2025-11-25")); !errors.Is(err, ErrConfig) {
			t.Fatal("invalid config accepted", err)
		}
	}
	if _, err := ConnectHTTP(context.Background(), HTTPConfig{Endpoint: srv.URL, RootCAs: x509.NewCertPool()}, httpFixtureConfig("2025-11-25")); !errors.Is(err, ErrConnect) {
		t.Fatal("untrusted TLS accepted", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	if _, err := ConnectHTTP(context.Background(), HTTPConfig{Endpoint: srv.URL, RootCAs: roots}, Config{}); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatal("unexpected handler invocation")
	}
}

func TestHTTPFiniteBodyAndRedirect(t *testing.T) {
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
	defer target.Close()
	for _, mode := range []string{"redirect", "known", "chunked", "exact", "encoding"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch mode {
				case "redirect":
					http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
				case "known":
					w.Header().Set("Content-Length", "1048577")
					_, _ = io.WriteString(w, strings.Repeat("x", maxFrame+1))
				case "chunked":
					w.(http.Flusher).Flush()
					_, _ = io.WriteString(w, strings.Repeat("x", maxFrame+1))
				case "exact":
					_, _ = io.WriteString(w, strings.Repeat("x", maxFrame))
				case "encoding":
					w.Header().Set("Content-Encoding", "gzip")
					_, _ = io.WriteString(w, "not supported")
				}
			}))
			defer srv.Close()
			tr, err := newHTTPTransport(HTTPConfig{Endpoint: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			req, _ := http.NewRequest("POST", srv.URL, strings.NewReader("{}"))
			res, err := tr.HTTPClient.Do(req)
			switch mode {
			case "known", "chunked":
				if !errors.Is(err, ErrLimit) {
					t.Fatal(err)
				}
			case "encoding":
				if !errors.Is(err, ErrUnsupported) {
					t.Fatal(err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				b, err := io.ReadAll(res.Body)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "exact" && len(b) != maxFrame {
					t.Fatal(len(b))
				}
				if mode == "redirect" && (res.StatusCode != 307 || redirected.Load() != 0) {
					t.Fatal("redirect followed")
				}
			}
			req, _ = http.NewRequest("GET", srv.URL, nil)
			if _, err = tr.HTTPClient.Do(req); !errors.Is(err, ErrConfig) {
				t.Fatal("GET accepted", err)
			}
		})
	}
}

func TestHTTPProtocolFailureNoReplay(t *testing.T) {
	for _, mode := range []string{"unauthorized", "interrupted", "oversize-tail", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			s := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
			s.AddTool(&sdk.Tool{Name: "echo", InputSchema: json.RawMessage(fixtureSchema)}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				return &sdk.CallToolResult{}, nil
			})
			h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, &sdk.StreamableHTTPOptions{JSONResponse: true})
			var calls, gets atomic.Int32
			entered := make(chan struct{})
			stopped := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					gets.Add(1)
					w.WriteHeader(405)
					return
				}
				if r.Method == "POST" {
					b, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
						return
					}
					r.Body = io.NopCloser(bytes.NewReader(b))
					var msg struct {
						Method string
						ID     json.RawMessage
					}
					if err = json.Unmarshal(b, &msg); err != nil {
						t.Error(err)
						return
					}
					if msg.Method == "tools/call" {
						calls.Add(1)
						switch mode {
						case "unauthorized":
							w.WriteHeader(401)
							_, _ = io.WriteString(w, "private-fixture")
						case "interrupted":
							w.Header().Set("Content-Type", "text/event-stream")
							_, _ = io.WriteString(w, "id: fixture\n\n")
						case "oversize-tail":
							w.Header().Set("Content-Type", "text/event-stream")
							w.(http.Flusher).Flush()
							fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"premature\"}]}}\n\n", msg.ID)
							_, _ = io.WriteString(w, strings.Repeat("x", maxFrame+1))
						case "cancel":
							close(entered)
							<-r.Context().Done()
							close(stopped)
						}
						return
					}
				}
				h.ServeHTTP(w, r)
			}))
			defer srv.Close()
			c, err := ConnectHTTP(context.Background(), HTTPConfig{Endpoint: srv.URL}, httpFixtureConfig("2025-11-25"))
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				res, err := c.call(ctx, "echo", json.RawMessage("{\"n\":1}"))
				if len(res.Text) != 0 {
					t.Error("failure returned text")
				}
				done <- err
			}()
			if mode == "cancel" {
				select {
				case <-entered:
				case <-time.After(4 * time.Second):
					t.Fatal("call not entered")
				}
				cancel()
			}
			select {
			case err = <-done:
				if err == nil || strings.Contains(err.Error(), "private-fixture") {
					t.Fatal("failure not redacted", err)
				}
				if mode == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("call did not terminate")
			}
			if mode == "cancel" {
				select {
				case <-stopped:
				case <-time.After(3 * time.Second):
					t.Fatal("request not canceled")
				}
			}
			if calls.Load() != 1 || gets.Load() != 0 {
				t.Fatalf("replay calls=%d gets=%d", calls.Load(), gets.Load())
			}
		})
	}
}
