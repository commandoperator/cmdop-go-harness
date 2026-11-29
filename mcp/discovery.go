package mcp

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	maxDiscoveryPages       = 8
	maxDiscoveryTools       = 128
	maxDiscoveryCursor      = 1024
	maxDiscoveryDescription = 2048
	maxDiscoveryMetadata    = 32 << 10
)

var ErrDiscovery = errors.New("mcp: discovery failed")

// DiscoveryConfig is independent of execution Config. Zero values select
// 15 seconds, four pages, and 64 tools; ProtocolVersion is required.
type DiscoveryConfig struct {
	ProtocolVersion string
	Timeout         time.Duration
	MaxPages        int
	MaxTools        int
}

// ToolInfo is untrusted display metadata, never a reviewed executable binding.
type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Catalog contains only metadata from SDK-returned pages. Complete means
// pagination ended within the configured budgets, not that the server
// disclosed every tool (the SDK may filter invalid definitions).
type Catalog struct {
	Tools    []ToolInfo `json:"tools"`
	Pages    int        `json:"pages"`
	Complete bool       `json:"complete"`
}

// DiscoverHTTP opens and closes a fresh discovery-only HTTP connection.
// Use the same endpoint trust policy as ConnectHTTP. No executable client or
// remotely supplied schema is returned. Never register tools from this data.
func DiscoverHTTP(ctx context.Context, h HTTPConfig, cfg DiscoveryConfig) (Catalog, error) {
	cfg, err := prepareDiscovery(ctx, cfg)
	if err != nil {
		return Catalog{}, err
	}
	t, err := newHTTPTransport(h)
	if err != nil {
		return Catalog{}, err
	}
	return discover(ctx, t, cfg)
}

// DiscoverIO uses a separate, already-open duplex stream. Configuration
// failure leaves ownership with the caller; once discovery begins the stream
// is owned and closed by this function, including on failure.
func DiscoverIO(ctx context.Context, stream io.ReadWriteCloser, cfg DiscoveryConfig) (Catalog, error) {
	cfg, err := prepareDiscovery(ctx, cfg)
	if err != nil {
		return Catalog{}, err
	}
	if nilStream(stream) {
		return Catalog{}, ErrConfig
	}
	owned := &sharedStream{ReadWriteCloser: stream}
	defer owned.Close()
	return discover(ctx, &sdk.IOTransport{Reader: owned, Writer: owned, MaxLineLength: maxFrame}, cfg)
}

func prepareDiscovery(ctx context.Context, cfg DiscoveryConfig) (DiscoveryConfig, error) {
	if err := ctx.Err(); err != nil {
		return DiscoveryConfig{}, err
	}
	if !supportedVersion(cfg.ProtocolVersion) {
		return DiscoveryConfig{}, ErrConfig
	}
	var ok bool
	cfg.Timeout, ok = timeout(cfg.Timeout, 15*time.Second)
	if !ok {
		return DiscoveryConfig{}, ErrConfig
	}
	if cfg.MaxPages == 0 {
		cfg.MaxPages = 4
	}
	if cfg.MaxTools == 0 {
		cfg.MaxTools = 64
	}
	if cfg.MaxPages < 1 || cfg.MaxPages > maxDiscoveryPages || cfg.MaxTools < 1 || cfg.MaxTools > maxDiscoveryTools {
		return DiscoveryConfig{}, ErrConfig
	}
	return cfg, nil
}

func discover(ctx context.Context, t sdk.Transport, cfg DiscoveryConfig) (out Catalog, err error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	s, err := connectSession(ctx, t, cfg.ProtocolVersion)
	if err != nil {
		return Catalog{}, err
	}
	defer func() {
		if closeErr := s.Close(); closeErr != nil && err == nil {
			out = Catalog{}
			err = ErrConnect
		}
		if err == nil && ctx.Err() != nil {
			out = Catalog{}
			err = ctx.Err()
		}
	}()
	out, err = readCatalog(ctx, s, cfg)
	return
}

type toolLister interface {
	ListTools(context.Context, *sdk.ListToolsParams) (*sdk.ListToolsResult, error)
}

func readCatalog(ctx context.Context, s toolLister, cfg DiscoveryConfig) (Catalog, error) {
	out := Catalog{Tools: make([]ToolInfo, 0, cfg.MaxTools)}
	cursors := map[string]bool{"": true}
	names := map[string]bool{}
	cursor := ""
	total := 0
	for out.Pages < cfg.MaxPages {
		if err := ctx.Err(); err != nil {
			return Catalog{}, err
		}
		page, err := s.ListTools(ctx, &sdk.ListToolsParams{Cursor: cursor})
		if ctx.Err() != nil {
			return Catalog{}, ctx.Err()
		}
		if err != nil || page == nil {
			return Catalog{}, ErrDiscovery
		}
		if page.ResultType != "" && page.ResultType != "complete" {
			return Catalog{}, ErrProtocol
		}
		out.Pages++
		next := page.NextCursor
		if len(next) > maxDiscoveryCursor || !utf8.ValidString(next) || strings.IndexFunc(next, unicode.IsControl) >= 0 {
			return Catalog{}, ErrProtocol
		}
		if next != "" && cursors[next] {
			return Catalog{}, ErrProtocol
		}
		for _, tool := range page.Tools {
			if len(out.Tools) == cfg.MaxTools {
				return out, nil
			}
			if tool == nil || !remoteName.MatchString(tool.Name) || names[tool.Name] || !validDescription(tool.Description) {
				return Catalog{}, ErrProtocol
			}
			n := len(tool.Name) + len(tool.Description)
			if n > maxDiscoveryMetadata-total {
				return Catalog{}, ErrLimit
			}
			total += n
			names[tool.Name] = true
			out.Tools = append(out.Tools, ToolInfo{Name: tool.Name, Description: tool.Description})
		}
		if next == "" {
			out.Complete = true
			return out, nil
		}
		if len(out.Tools) == cfg.MaxTools {
			return out, nil
		}
		cursors[next] = true
		cursor = next
	}
	return out, nil
}

func validDescription(s string) bool {
	return len(s) <= maxDiscoveryDescription && utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r'
	}) < 0
}
