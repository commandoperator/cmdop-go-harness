package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	agent "github.com/commandoperator/cmdop-go-harness"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func open(t *testing.T, cfg Config) (string, *Workspace) {
	t.Helper()
	dir := t.TempDir()
	w, err := Open(dir, cfg)
	must(t, err)
	t.Cleanup(func() { must(t, w.Close()) })
	return dir, w
}
func seed(t *testing.T, dir, name, content string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0640))
}
func snapshot(t *testing.T, w *Workspace, path string) Snapshot {
	t.Helper()
	s, err := w.Read(context.Background(), path)
	must(t, err)
	return s
}
func is(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func TestReadOnlyAndClose(t *testing.T) {
	dir, w := open(t, Config{})
	ctx := context.Background()
	seed(t, dir, "a.txt", "hello")
	s := snapshot(t, w, "a.txt")
	if s.Content != "hello" || len(s.Revision) != 64 {
		t.Fatal(s)
	}
	tools, err := w.Tools()
	must(t, err)
	if len(tools) != 3 {
		t.Fatalf("read-only tools: %d", len(tools))
	}
	_, err = w.Create(ctx, "b", "new")
	is(t, err, ErrReadOnly)
	_, err = w.Replace(ctx, "a.txt", s.Revision, "new")
	is(t, err, ErrReadOnly)
	_, err = w.Edit(ctx, "a.txt", s.Revision, "hello", "new")
	is(t, err, ErrReadOnly)
	must(t, w.Close())
	_, err = w.Read(ctx, "a.txt")
	is(t, err, ErrClosed)
}
func TestPathAndSymlinkBoundaries(t *testing.T) {
	dir, w := open(t, Config{Writable: true})
	ctx := context.Background()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	must(t, os.WriteFile(outside, []byte("outside"), 0600))
	must(t, os.Mkdir(filepath.Join(dir, "sub"), 0700))
	seed(t, dir, ".env", "secret")
	for _, p := range []string{"../secret.txt", outside, "/absolute", "a/../b", "a\\b", "C:thing", ".", ".git/config", ".env", ".ENV.local", ".ssh/id", ".agent-workspace-tmp-test", "sub//a", "sub/", "sub/."} {
		_, err := w.Read(ctx, p)
		is(t, err, ErrPath)
		_, err = w.Create(ctx, p, "new")
		is(t, err, ErrPath)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err == nil {
		_, err = w.Read(ctx, "link")
		is(t, err, ErrNotRegular)
		_, err = w.Create(ctx, "link", "new")
		is(t, err, ErrExists)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(dir, "linkdir")); err == nil {
		_, err = w.Read(ctx, "linkdir/secret.txt")
		is(t, err, ErrNotRegular)
		_, err = w.Create(ctx, "linkdir/new.txt", "new")
		is(t, err, ErrNotRegular)
	}
	_, err := w.Read(ctx, "sub")
	is(t, err, ErrNotRegular)
	_, err = w.Create(ctx, "missing/new.txt", "new")
	is(t, err, ErrMissing)
	m, err := w.Create(ctx, "sub/a.txt", "ok")
	must(t, err)
	if m.Path != "sub/a.txt" || m.Bytes != 2 {
		t.Fatal(m)
	}
	out, err := os.ReadFile(outside)
	must(t, err)
	if string(out) != "outside" {
		t.Fatal("outside changed")
	}
}

func TestReadBoundsAndText(t *testing.T) {
	dir, w := open(t, Config{Writable: true, MaxFileBytes: 8})
	ctx := context.Background()
	seed(t, dir, "big", strings.Repeat("x", 9))
	seed(t, dir, "nul", "a\x00b")
	seed(t, dir, "invalid", "\xff")
	for name, want := range map[string]error{"big": ErrTooLarge, "nul": ErrText, "invalid": ErrText} {
		s, err := w.Read(ctx, name)
		is(t, err, want)
		if s.Revision != "" {
			t.Fatal("revision for failed read")
		}
	}
	_, err := w.Create(ctx, "too-big", strings.Repeat("x", 9))
	is(t, err, ErrTooLarge)
	_, err = w.Create(ctx, "bad", "\xff")
	is(t, err, ErrText)
	_, err = w.Create(ctx, "empty", "")
	must(t, err)
	if snapshot(t, w, "empty").Content != "" {
		t.Fatal("empty file")
	}
}

func TestCreateReplaceAndSameMtimeChange(t *testing.T) {
	dir, w := open(t, Config{Writable: true})
	ctx := context.Background()
	m, err := w.Create(ctx, "a", "one")
	must(t, err)
	_, err = w.Create(ctx, "a", "two")
	is(t, err, ErrExists)
	s := snapshot(t, w, "a")
	if m.Revision != s.Revision || s.Content != "one" {
		t.Fatal(s)
	}
	info, err := os.Stat(filepath.Join(dir, "a"))
	must(t, err)
	seed(t, dir, "a", "two")
	must(t, os.Chtimes(filepath.Join(dir, "a"), info.ModTime(), info.ModTime()))
	_, err = w.Replace(ctx, "a", s.Revision, "three")
	is(t, err, ErrRevision)
	_, err = w.Edit(ctx, "a", s.Revision, "two", "three")
	is(t, err, ErrRevision)
	_, err = w.Replace(ctx, "a", "", "three")
	is(t, err, ErrRevision)
	fresh := snapshot(t, w, "a")
	m, err = w.Replace(ctx, "a", fresh.Revision, "three")
	must(t, err)
	if snapshot(t, w, "a").Revision != m.Revision {
		t.Fatal("incorrect receipt")
	}
	entries, err := os.ReadDir(dir)
	must(t, err)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), tempPrefix) {
			t.Fatal("temporary file left")
		}
	}
}

func TestEditExactAndPreserveLineEndings(t *testing.T) {
	dir, w := open(t, Config{Writable: true})
	ctx := context.Background()
	original := "    return 1\r\n    other()\r\n"
	seed(t, dir, "a", original)
	s := snapshot(t, w, "a")
	for _, tc := range []struct {
		old, new string
		want     error
	}{
		{"", "x", ErrMatch}, {"missing", "x", ErrMatch}, {"  return 1", "  return 2", ErrMatch},
		{"    return 1\r\n", "    return 2\n", ErrLineEnding},
	} {
		_, err := w.Edit(ctx, "a", s.Revision, tc.old, tc.new)
		is(t, err, tc.want)
		if snapshot(t, w, "a").Content != original {
			t.Fatal("failed edit modified file")
		}
	}
	_, err := w.Edit(ctx, "a", s.Revision, "    return 1", "    return 2")
	must(t, err)
	if snapshot(t, w, "a").Content != "    return 2\r\n    other()\r\n" {
		t.Fatal("line ending changed")
	}
	seed(t, dir, "b", "aaaa")
	s = snapshot(t, w, "b")
	_, err = w.Edit(ctx, "b", s.Revision, "aa", "b")
	is(t, err, ErrMatch)
	_, err = w.Edit(ctx, "b", s.Revision, "aaa", "b")
	is(t, err, ErrMatch)
}
func TestCooperatingConcurrentWriters(t *testing.T) {
	_, w := open(t, Config{Writable: true})
	ctx := context.Background()
	m, err := w.Create(ctx, "a", "old")
	must(t, err)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, s := range []string{"first", "second"} {
		wg.Go(func() { _, err := w.Replace(ctx, "a", m.Revision, s); results <- err })
	}
	wg.Wait()
	close(results)
	ok, stale := 0, 0
	for e := range results {
		if e == nil {
			ok++
		} else if errors.Is(e, ErrRevision) {
			stale++
		} else {
			t.Fatal(e)
		}
	}
	if ok != 1 || stale != 1 {
		t.Fatalf("success=%d stale=%d", ok, stale)
	}
}
func TestCancelBeforeEffects(t *testing.T) {
	_, w := open(t, Config{Writable: true})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := w.Create(ctx, "a", "new")
	is(t, err, context.Canceled)
	_, err = w.Read(context.Background(), "a")
	is(t, err, ErrMissing)
}

type modelFunc func(context.Context, agent.ModelRequest, func(string) error) (agent.ModelResponse, error)

func (f modelFunc) Complete(ctx context.Context, r agent.ModelRequest, e func(string) error) (agent.ModelResponse, error) {
	return f(ctx, r, e)
}

func TestToolsEndToEnd(t *testing.T) {
	dir, w := open(t, Config{Writable: true})
	seed(t, dir, "a.txt", "one")
	tools, err := w.Tools()
	must(t, err)
	if len(tools) != 6 {
		t.Fatalf("tools=%d", len(tools))
	}
	step := 0
	model := modelFunc(func(_ context.Context, r agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
		step++
		last := r.Messages[len(r.Messages)-1]
		call := func(id, name, args string) agent.ModelResponse {
			return agent.ModelResponse{ToolCalls: []agent.ToolCall{{ID: id, Name: name, Arguments: args}}}
		}
		switch step {
		case 1:
			return call("1", "read_file", "{\"path\":\"a.txt\"}"), nil
		case 2:
			var s Snapshot
			if last.ToolError {
				t.Fatal(last.Text)
			}
			must(t, json.Unmarshal([]byte(last.Text), &s))
			// Simulate an external edit after the read.
			seed(t, dir, "a.txt", "two")
			b, err := json.Marshal(map[string]string{"path": s.Path, "revision": s.Revision, "content": "three"})
			must(t, err)
			return call("2", "replace_file", string(b)), nil
		case 3:
			if !last.ToolError || !strings.Contains(last.Text, "read the file again") {
				t.Fatal(last)
			}
			return agent.ModelResponse{Text: "File changed; needs another read."}, nil
		default:
			t.Fatal("unexpected step")
			return agent.ModelResponse{}, nil
		}
	})
	a, err := agent.New(agent.Config{Model: model, Tools: tools})
	must(t, err)
	r, err := a.Run(context.Background(), agent.Request{Prompt: "edit"})
	must(t, err)
	if r.ToolCalls != 2 || snapshot(t, w, "a.txt").Content != "two" {
		t.Fatal(r)
	}
}

func TestToolOutputCapAndNullInput(t *testing.T) {
	dir, w := open(t, Config{Writable: true, MaxFileBytes: 80 << 10})
	seed(t, dir, "a", strings.Repeat("<", 20<<10))
	tools, err := w.Tools()
	must(t, err)
	step := 0
	model := modelFunc(func(_ context.Context, r agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
		step++
		switch step {
		case 1:
			return agent.ModelResponse{ToolCalls: []agent.ToolCall{{ID: "1", Name: "read_file", Arguments: "{\"path\":\"a\"}"}}}, nil
		case 2:
			last := r.Messages[len(r.Messages)-1]
			if !last.ToolError || strings.Contains(last.Text, "revision") {
				t.Fatal(last)
			}
			return agent.ModelResponse{ToolCalls: []agent.ToolCall{{ID: "2", Name: "create_file", Arguments: "{\"path\":\"b\",\"content\":null}"}}}, nil
		case 3:
			if !r.Messages[len(r.Messages)-1].ToolError {
				t.Fatal("null accepted")
			}
			return agent.ModelResponse{Text: "done"}, nil
		default:
			t.Fatal("unexpected step")
			return agent.ModelResponse{}, nil
		}
	})
	a, err := agent.New(agent.Config{Model: model, Tools: tools})
	must(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err = a.Run(ctx, agent.Request{Prompt: "test"})
	must(t, err)
	_, err = w.Read(ctx, "b")
	is(t, err, ErrMissing)
}
