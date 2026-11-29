package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func discoveryServer(t *testing.T, calls *atomic.Int32) *sdk.Server {
	t.Helper()
	s := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, &sdk.ServerOptions{PageSize: 1})
	for _, name := range []string{"alpha", "beta", "gamma"} {
		s.AddTool(&sdk.Tool{Name: name, Description: "Untrusted " + name, InputSchema: json.RawMessage(`{"type":"object","properties":{"region":{"type":"string","x-mcp-header":"Region"},"n":{"type":"integer","maximum":9007199254740993}}}`)}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			calls.Add(1)
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "fixture"}}}, nil
		})
	}
	return s
}

func TestDiscoverHTTPSeparateConnection(t *testing.T) {
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		for _, jsonMode := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/json=%t", version, jsonMode), func(t *testing.T) {
				var calls, lists, gets, mirrored atomic.Int32
				s := discoveryServer(t, &calls)
				h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, &sdk.StreamableHTTPOptions{JSONResponse: jsonMode, Stateless: version == "2026-07-28"})
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == "GET" {
						gets.Add(1)
					}
					if r.Header.Get("Mcp-Param-Region") != "" {
						mirrored.Add(1)
					}
					if r.Method == "POST" {
						b, err := io.ReadAll(r.Body)
						if err != nil {
							t.Error(err)
							return
						}
						r.Body = io.NopCloser(bytes.NewReader(b))
						var msg struct{ Method string }
						if err = json.Unmarshal(b, &msg); err != nil {
							t.Error(err)
							return
						}
						if msg.Method == "tools/list" {
							lists.Add(1)
						}
					}
					h.ServeHTTP(w, r)
				}))
				defer srv.Close()
				cfg := DiscoveryConfig{ProtocolVersion: version, Timeout: 3 * time.Second}
				endpoint := HTTPConfig{Endpoint: srv.URL}
				cat, err := DiscoverHTTP(context.Background(), endpoint, cfg)
				if err != nil || !cat.Complete || cat.Pages != 3 || len(cat.Tools) != 3 {
					t.Fatalf("catalog=%+v err=%v", cat, err)
				}
				if calls.Load() != 0 || lists.Load() != 3 || gets.Load() != 0 {
					t.Fatal("unexpected discovery requests")
				}
				for i, n := range []string{"alpha", "beta", "gamma"} {
					if cat.Tools[i] != (ToolInfo{Name: n, Description: "Untrusted " + n}) {
						t.Fatal(cat.Tools)
					}
				}
				b, err := json.Marshal(cat)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(b), "inputSchema") || strings.Contains(string(b), exactInteger) || strings.Contains(string(b), "x-mcp-header") {
					t.Fatal("schema exposed", string(b))
				}
				// The executable client is a new instance, with its own locally reviewed schema.
				runner, err := ConnectHTTP(context.Background(), endpoint, Config{ProtocolVersion: version, Bindings: []Binding{bind("approved", "alpha", `{"type":"object","properties":{"region":{"type":"string"}}}`)}})
				if err != nil {
					t.Fatal(err)
				}
				defer runner.Close()
				// A reviewed call without the annotated argument works.
				result, err := runner.call(context.Background(), "alpha", json.RawMessage(`{}`))
				if err != nil || len(result.Text) != 1 || calls.Load() != 1 || mirrored.Load() != 0 || lists.Load() != 3 {
					t.Fatal("ordinary reviewed call failed", result, err)
				}
				// A strict modern server requires an annotation-derived header.
				// We deliberately do not derive authority from discovery, so
				// this call fails closed rather than silently mirroring it.
				result, err = runner.call(context.Background(), "alpha", json.RawMessage(`{"region":"fixture-region"}`))
				if version == "2026-07-28" {
					if !errors.Is(err, ErrRemote) || len(result.Text) != 0 || calls.Load() != 1 {
						t.Fatal("annotated argument was not rejected", result, err, calls.Load())
					}
				} else if err != nil || len(result.Text) != 1 || calls.Load() != 2 {
					t.Fatal("legacy reviewed call failed", result, err)
				}
				if mirrored.Load() != 0 || lists.Load() != 3 {
					t.Fatal("discovery authority leaked into execution")
				}
			})
		}
	}
}

func TestDiscoverIOOwnership(t *testing.T) {
	var calls atomic.Int32
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	stream := &countedStream{Conn: b}
	if _, err := DiscoverIO(context.Background(), stream, DiscoveryConfig{}); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
	if stream.closes.Load() != 0 {
		t.Fatal("closed invalid configuration stream")
	}
	s := discoveryServer(t, &calls)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ss, err := s.Connect(ctx, &sdk.IOTransport{Reader: a, Writer: a, MaxLineLength: maxFrame}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cat, err := DiscoverIO(ctx, stream, DiscoveryConfig{ProtocolVersion: "2026-07-28", MaxPages: 1})
	if err != nil || cat.Complete || cat.Pages != 1 || len(cat.Tools) != 1 {
		t.Fatal(cat, err)
	}
	if stream.closes.Load() != 1 || calls.Load() != 0 {
		t.Fatal("bad ownership or unexpected execution")
	}
}

type catalogLister func(context.Context, *sdk.ListToolsParams) (*sdk.ListToolsResult, error)

func (f catalogLister) ListTools(ctx context.Context, p *sdk.ListToolsParams) (*sdk.ListToolsResult, error) {
	return f(ctx, p)
}
func metaTool(name string) *sdk.Tool { return &sdk.Tool{Name: name, Description: "fixture"} }

func TestCatalogLimits(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		pages, tools, wantPages, wantTools int
		complete                           bool
	}{
		{"exact page", 1, 3, 1, 3, false}, {"exact tools", 4, 3, 1, 3, false}, {"midpage", 4, 2, 1, 2, false}, {"complete", 2, 7, 2, 6, true}, {"end exact", 2, 6, 2, 6, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			l := catalogLister(func(_ context.Context, p *sdk.ListToolsParams) (*sdk.ListToolsResult, error) {
				calls++
				if calls == 1 && p.Cursor == "" {
					return &sdk.ListToolsResult{Tools: []*sdk.Tool{metaTool("a"), metaTool("b"), metaTool("c")}, NextCursor: "page2"}, nil
				}
				if calls == 2 && p.Cursor == "page2" {
					return &sdk.ListToolsResult{Tools: []*sdk.Tool{metaTool("d"), metaTool("e"), metaTool("f")}}, nil
				}
				return nil, errors.New("unexpected page")
			})
			cat, err := readCatalog(context.Background(), l, DiscoveryConfig{MaxPages: tc.pages, MaxTools: tc.tools})
			if err != nil || cat.Pages != tc.wantPages || len(cat.Tools) != tc.wantTools || cat.Complete != tc.complete || calls != tc.wantPages {
				t.Fatal(cat, err, calls)
			}
		})
	}
}
func TestCatalogMalformedAndFailures(t *testing.T) {
	for _, mode := range []string{"repeat", "duplicate", "badname", "niltool", "description", "control", "cursor", "resulttype", "metadata", "remote", "nilpage", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			want := ErrProtocol
			l := catalogLister(func(_ context.Context, p *sdk.ListToolsParams) (*sdk.ListToolsResult, error) {
				calls++
				page := &sdk.ListToolsResult{Tools: []*sdk.Tool{metaTool("a")}, NextCursor: "second"}
				if calls == 1 {
					return page, nil
				}
				page.NextCursor = ""
				page.Tools = []*sdk.Tool{metaTool("b")}
				switch mode {
				case "repeat":
					page.NextCursor = "second"
				case "duplicate":
					page.Tools = []*sdk.Tool{metaTool("a")}
				case "badname":
					page.Tools = []*sdk.Tool{metaTool("bad name")}
				case "niltool":
					page.Tools = []*sdk.Tool{nil}
				case "description":
					page.Tools[0].Description = strings.Repeat("x", maxDiscoveryDescription+1)
				case "control":
					page.Tools[0].Description = "bad\x00"
				case "cursor":
					page.NextCursor = strings.Repeat("x", maxDiscoveryCursor+1)
				case "resulttype":
					page.ResultType = "future"
				case "metadata":
					for i := 0; i < 32; i++ {
						page.Tools = append(page.Tools, &sdk.Tool{Name: fmt.Sprintf("x%d", i), Description: strings.Repeat("x", maxDiscoveryDescription)})
					}
					want = ErrLimit
				case "remote":
					want = ErrDiscovery
					return nil, errors.New("private fixture error")
				case "nilpage":
					want = ErrDiscovery
					return nil, nil
				case "cancel":
					want = context.Canceled
					cancel()
				}
				return page, nil
			})
			cat, err := readCatalog(ctx, l, DiscoveryConfig{MaxPages: 4, MaxTools: 64})
			if !errors.Is(err, want) || len(cat.Tools) != 0 || cat.Pages != 0 || cat.Complete || calls != 2 {
				t.Fatal(cat, err, want, calls)
			}
			if strings.Contains(err.Error(), "private fixture") {
				t.Fatal("remote error exposed")
			}
		})
	}
}

func TestDiscoveryConfig(t *testing.T) {
	ctx := context.Background()
	for _, cfg := range []DiscoveryConfig{
		{}, {ProtocolVersion: "wrong"}, {ProtocolVersion: "2025-11-25", MaxPages: -1},
		{ProtocolVersion: "2025-11-25", MaxPages: 9}, {ProtocolVersion: "2025-11-25", MaxTools: 129},
		{ProtocolVersion: "2025-11-25", MaxTools: -1}, {ProtocolVersion: "2025-11-25", Timeout: -time.Second},
		{ProtocolVersion: "2025-11-25", Timeout: 3 * time.Minute},
	} {
		if _, err := DiscoverHTTP(ctx, HTTPConfig{Endpoint: "http://127.0.0.1"}, cfg); !errors.Is(err, ErrConfig) {
			t.Fatal(err)
		}
	}
	if _, err := DiscoverHTTP(ctx, HTTPConfig{}, DiscoveryConfig{ProtocolVersion: "2025-11-25"}); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
	if _, err := DiscoverIO(ctx, nil, DiscoveryConfig{ProtocolVersion: "2025-11-25"}); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
	cfg, err := prepareDiscovery(ctx, DiscoveryConfig{ProtocolVersion: "2025-11-25"})
	if err != nil || cfg.Timeout != 15*time.Second || cfg.MaxPages != 4 || cfg.MaxTools != 64 {
		t.Fatal(cfg, err)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, err = DiscoverHTTP(canceled, HTTPConfig{}, cfg); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
