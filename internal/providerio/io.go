// Package providerio implements shared, per-completion I/O policy for SDKs.
// Provider-specific message and terminal validation lives in each adapter.
package providerio

import (
	"errors"
	"io"
	"net/http"
	"sync"

	"github.com/anthropics/anthropic-sdk-go/v2/packages/ssestream"
)

const MaxErrorBytes = 64 << 10

// Guard is a per-call SDK HTTP doer. It refuses repeat attempts, preserves the
// HTTP status before the SDK parses error JSON and owns response cleanup.
type Guard struct {
	Client *http.Client
	body   io.ReadCloser
	status int
	called bool
}

func (g *Guard) Do(req *http.Request) (*http.Response, error) {
	if g.called {
		return nil, errors.New("provider: repeated request refused")
	}
	g.called = true
	resp, err := g.Client.Do(req)
	if err != nil || resp == nil {
		return resp, err
	}
	g.status = resp.StatusCode
	if resp.Body != nil {
		var reader io.Reader = resp.Body
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			reader = io.LimitReader(resp.Body, MaxErrorBytes)
		}
		body := &guardedBody{Reader: reader, closer: resp.Body}
		g.body = body
		resp.Body = body
	}
	return resp, nil
}

func (g *Guard) Status() int { return g.status }
func (g *Guard) Close() {
	if g.body != nil {
		_ = g.body.Close()
	}
}

type guardedBody struct {
	io.Reader
	closer io.Closer
	once   sync.Once
	err    error
}

func (b *guardedBody) Close() error {
	b.once.Do(func() { b.err = b.closer.Close() })
	return b.err
}

// Decoder reuses the maintained SDK framing implementation already used in
// the Messages adapter. Unlike the OpenAI v3.108.0 decoder it yields named
// events without data, including error events. No global decoder registration.
// The caller retains body ownership, bounds input and validates each frame.
func Decoder(reader io.Reader) ssestream.Decoder {
	return ssestream.NewDecoder(&http.Response{Body: io.NopCloser(reader)})
}
