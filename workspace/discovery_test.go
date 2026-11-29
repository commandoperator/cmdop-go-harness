package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	agent "github.com/commandoperator/cmdop-go-harness"
)

func TestDiscoveryGlobAndBoundaries(t *testing.T) {
	dir, w := open(t, Config{})
	ctx := context.Background()
	for _, d := range []string{"src", "src/nested", ".git", ".ssh"} {
		must(t, os.Mkdir(filepath.Join(dir, d), 0700))
	}
	for name, content := range map[string]string{
		"a.go": "package a", "z.txt": "text", "src/a.go": "package src",
		"src/nested/z.go": "package nested", "src/other.txt": "other",
		".git/hidden.go": "private-fixture", ".ssh/key.go": "private-fixture",
		".env.local": "private-fixture",
	} {
		seed(t, dir, name, content)
	}
	outside := t.TempDir()
	seed(t, outside, "outside.go", "private-fixture")
	links := 0
	for name, target := range map[string]string{"escape": outside, "inside-link": filepath.Join(dir, "src"), "link.go": filepath.Join(outside, "outside.go")} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err == nil {
			links++
		} else {
			t.Logf("symlink fixture unavailable: %s", name)
		}
	}
	r, err := w.List(ctx, ListOptions{Recursive: true, Glob: "**/*.go"})
	must(t, err)
	var paths []string
	for _, e := range r.Entries {
		paths = append(paths, e.Path)
		if e.Kind != "file" {
			t.Fatal(e)
		}
	}
	want := []string{"a.go", "src/a.go", "src/nested/z.go"}
	if !reflect.DeepEqual(paths, want) || r.Stats.Truncated || r.Stats.SkippedExcluded != 3 || r.Stats.SkippedSpecial != links {
		t.Fatalf("%+v", r)
	}
	r, err = w.List(ctx, ListOptions{Path: "src", Glob: "*.go"})
	must(t, err)
	if len(r.Entries) != 1 || r.Entries[0].Path != "src/a.go" {
		t.Fatal(r)
	}
	r, err = w.List(ctx, ListOptions{Path: "src"})
	must(t, err)
	if len(r.Entries) != 3 || r.Entries[1].Kind != "directory" || r.Entries[1].Path != "src/nested" {
		t.Fatal(r)
	}
	for _, p := range []string{"../outside", "/", "src/../", "escape", "inside-link", "escape/outside.go", ".git", ".env.local", "a.go"} {
		if _, err = w.List(ctx, ListOptions{Path: p}); err == nil {
			t.Errorf("invalid directory accepted: %q", p)
		}
	}
	for _, g := range []string{"../*.go", "/etc/*", "a/**/**/b", "a/**b", "{a,b}", "a\\b", "[", "a/./b", "a/***", "a/*/*/*/*/*/*/*/*/*"} {
		_, err = w.List(ctx, ListOptions{Glob: g})
		is(t, err, ErrPattern)
	}
}

func TestSearchLiteralRegexAndCoverage(t *testing.T) {
	dir, w := open(t, Config{MaxFileBytes: 2048})
	ctx := context.Background()
	must(t, os.Mkdir(filepath.Join(dir, "src"), 0700))
	seed(t, dir, "src/a.txt", "zero\r\né needle needle\r\nNEEDLE\n")
	seed(t, dir, "src/b.txt", strings.Repeat("界", 250)+"needle"+strings.Repeat("界", 250))
	seed(t, dir, "src/c.txt", "needle\x00binary")
	seed(t, dir, "src/d.txt", strings.Repeat("x", 2049))
	seed(t, dir, "src/e.txt", "needle\xff")
	seed(t, dir, "src/no.go", "needle")
	seed(t, dir, ".env", "needle")
	r, err := w.Search(ctx, SearchOptions{Path: "src", Glob: "**/*.txt", Query: "needle"})
	must(t, err)
	if len(r.Matches) != 2 || r.Matches[0].Path != "src/a.txt" || r.Matches[0].Line != 2 || r.Matches[0].ByteColumn != 4 || r.Matches[0].Excerpt != "é needle needle" {
		t.Fatalf("%+v", r)
	}
	b := r.Matches[1]
	if b.ByteColumn != 751 || !b.ExcerptTruncated || len(b.Excerpt) > maxExcerptBytes || !utf8.ValidString(b.Excerpt) || !strings.Contains(b.Excerpt, "needle") {
		t.Fatal(b)
	}
	if r.Stats.SkippedNonText != 2 || r.Stats.SkippedOversized != 1 || r.Stats.FilesExamined != 4 || r.Stats.Truncated {
		t.Fatal(r.Stats)
	}
	r, err = w.Search(ctx, SearchOptions{Path: "src", Glob: "*.txt", Query: "(?i)needle", Regex: true})
	must(t, err)
	if len(r.Matches) != 3 || r.Matches[1].Line != 3 {
		t.Fatal(r)
	}
	r, err = w.Search(ctx, SearchOptions{Path: "src", Glob: "*.txt", Query: "absent"})
	must(t, err)
	if len(r.Matches) != 0 || r.Matches == nil || r.Stats.Truncated {
		t.Fatal(r)
	}
	for _, o := range []SearchOptions{{Query: ""}, {Query: "\n"}, {Query: "[", Regex: true}, {Query: strings.Repeat("x", 257)}} {
		_, err = w.Search(ctx, o)
		is(t, err, ErrQuery)
	}
}

func TestDiscoveryResultAndOutputBudgets(t *testing.T) {
	dir, w := open(t, Config{})
	ctx := context.Background()
	seed(t, dir, "a", "needle\nneedle\n")
	seed(t, dir, "b", "other")
	r, err := w.List(ctx, ListOptions{Limit: 1})
	must(t, err)
	if len(r.Entries) != 1 || !r.Stats.Truncated || r.Stats.StopReason != "result_limit" {
		t.Fatal(r)
	}
	r, err = w.List(ctx, ListOptions{Limit: 2})
	must(t, err)
	if len(r.Entries) != 2 || r.Stats.Truncated {
		t.Fatal(r)
	}
	_, err = w.List(ctx, ListOptions{Limit: 201})
	is(t, err, ErrDiscoveryLimit)
	s, err := w.Search(ctx, SearchOptions{Query: "needle", Limit: 1})
	must(t, err)
	if len(s.Matches) != 1 || s.Stats.StopReason != "result_limit" {
		t.Fatal(s)
	}
	seed(t, dir, "c", strings.Repeat(strings.Repeat("<", 512)+"\n", 80))
	s, err = w.Search(ctx, SearchOptions{Query: "<", Limit: 200})
	must(t, err)
	raw, err := json.Marshal(s)
	must(t, err)
	if s.Stats.StopReason != "output_limit" || len(s.Matches) == 0 || len(raw) > discoveryJSONBudget {
		t.Fatalf("matches=%d bytes=%d stats=%+v", len(s.Matches), len(raw), s.Stats)
	}
}

func TestDiscoveryEntryDepthAndReadBudgets(t *testing.T) {
	ctx := context.Background()
	t.Run("entry", func(t *testing.T) {
		dir, w := open(t, Config{})
		for i := 0; i <= maxDiscoveryEntries; i++ {
			seed(t, dir, fmt.Sprintf("f%05d", i), "")
		}
		r, err := w.List(ctx, ListOptions{})
		must(t, err)
		if len(r.Entries) != 0 || r.Stats.StopReason != "entry_limit" || r.Stats.EntriesRead != maxDiscoveryEntries+1 {
			t.Fatal(r)
		}
	})
	t.Run("depth", func(t *testing.T) {
		dir, w := open(t, Config{})
		p := dir
		for i := 0; i < maxDiscoveryDepth+2; i++ {
			p = filepath.Join(p, "d")
			must(t, os.Mkdir(p, 0700))
		}
		r, err := w.List(ctx, ListOptions{Recursive: true, Glob: "*.txt"})
		must(t, err)
		if r.Stats.StopReason != "depth_limit" {
			t.Fatal(r)
		}
	})
	t.Run("file", func(t *testing.T) {
		dir, w := open(t, Config{MaxFileBytes: 1})
		for i := 0; i <= maxDiscoveryFiles; i++ {
			seed(t, dir, fmt.Sprintf("f%03d", i), "x")
		}
		r, err := w.Search(ctx, SearchOptions{Query: "z"})
		must(t, err)
		if r.Stats.StopReason != "file_limit" || r.Stats.FilesExamined != maxDiscoveryFiles {
			t.Fatal(r)
		}
	})
	t.Run("read", func(t *testing.T) {
		dir, w := open(t, Config{MaxFileBytes: maxAllowedBytes})
		for i := 0; i < 9; i++ {
			seed(t, dir, fmt.Sprintf("f%d", i), "x")
		}
		r, err := w.Search(ctx, SearchOptions{Query: "z"})
		must(t, err)
		if r.Stats.StopReason != "read_limit" || r.Stats.FilesExamined != 7 || r.Stats.ReadBudgetBytes > maxDiscoveryReadBytes {
			t.Fatal(r)
		}
	})
}

func TestDiscoveryCancelAndClosed(t *testing.T) {
	_, w := open(t, Config{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := w.List(ctx, ListOptions{})
	is(t, err, context.Canceled)
	_, err = w.Search(ctx, SearchOptions{Query: "x"})
	is(t, err, context.Canceled)
	must(t, w.Close())
	_, err = w.List(context.Background(), ListOptions{})
	is(t, err, ErrClosed)
	_, err = w.Search(context.Background(), SearchOptions{Query: "x"})
	is(t, err, ErrClosed)
}

func TestDiscoveryToolsEndToEnd(t *testing.T) {
	dir, w := open(t, Config{})
	seed(t, dir, "a.go", "package a\nneedle\n")
	tools, err := w.Tools()
	must(t, err)
	step := 0
	model := modelFunc(func(_ context.Context, r agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
		step++
		last := r.Messages[len(r.Messages)-1]
		call := func(id, name, args string) agent.ModelResponse {
			return agent.ModelResponse{ToolCalls: []agent.ToolCall{{ID: id, Name: name, Arguments: args}}}
		}
		switch step {
		case 1:
			return call("1", "list_files", "{\"glob\":\"**/*.go\",\"recursive\":true}"), nil
		case 2:
			var out ListResult
			if last.ToolError {
				t.Fatal(last.Text)
			}
			must(t, json.Unmarshal([]byte(last.Text), &out))
			if len(out.Entries) != 1 || out.Entries[0].Path != "a.go" {
				t.Fatal(out)
			}
			return call("2", "search_files", "{\"query\":\"needle\",\"glob\":\"**/*.go\"}"), nil
		case 3:
			var out SearchResult
			if last.ToolError {
				t.Fatal(last.Text)
			}
			must(t, json.Unmarshal([]byte(last.Text), &out))
			if len(out.Matches) != 1 || out.Matches[0].Line != 2 {
				t.Fatal(out)
			}
			return call("3", "search_files", "{\"query\":\"[\",\"regex\":true}"), nil
		case 4:
			if !last.ToolError || !strings.Contains(last.Text, ErrQuery.Error()) {
				t.Fatal(last)
			}
			return agent.ModelResponse{Text: "done"}, nil
		default:
			t.Fatal("unexpected step")
			return agent.ModelResponse{}, nil
		}
	})
	a, err := agent.New(agent.Config{Model: model, Tools: tools})
	must(t, err)
	r, err := a.Run(context.Background(), agent.Request{Prompt: "find"})
	must(t, err)
	if r.ToolCalls != 3 || r.Text != "done" {
		t.Fatal(r)
	}
}
