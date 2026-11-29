package providerio

import (
	"errors"
	"io"
	"net/http"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type endlessBody struct{ n, closes int }

func (b *endlessBody) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	b.n += len(p)
	if b.n > MaxErrorBytes+4096 {
		return 0, errors.New("unbounded")
	}
	return len(p), nil
}
func (b *endlessBody) Close() error { b.closes++; return nil }
func TestGuardBoundsAndOwnsBody(t *testing.T) {
	b := &endlessBody{}
	calls := 0
	g := Guard{Client: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 429, Header: make(http.Header), Body: b, Request: r}, nil
	})}}
	req, err := http.NewRequest("POST", "https://example.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := g.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	p, err := io.ReadAll(res.Body)
	if err != nil || len(p) != MaxErrorBytes || g.Status() != 429 {
		t.Fatalf("bytes=%d status=%d err=%v", len(p), g.Status(), err)
	}
	_ = res.Body.Close()
	g.Close()
	g.Close()
	if _, err := g.Do(req); err == nil {
		t.Fatal("repeat accepted")
	}
	if calls != 1 || b.closes != 1 || b.n != MaxErrorBytes {
		t.Fatalf("calls=%d closes=%d read=%d", calls, b.closes, b.n)
	}
}
