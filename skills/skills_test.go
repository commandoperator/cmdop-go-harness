package skills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agent "github.com/commandoperator/cmdop-go-harness"
)

func skill(name, body string) string {
	return "---\nname: " + name + "\ndescription: Example skill\n---\n" + body
}

func writeSkill(t *testing.T, root, name, raw string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestParseStandardMetadata(t *testing.T) {
	raw := "---\r\nname: report-skill\r\ndescription: >-\r\n  Create clear reports\r\n  from supplied data.\r\nlicense: MIT\r\ncompatibility: Local input only\r\nmetadata:\r\n  version: \"1.0\"\r\nallowed-tools: Read Bash(git:*)\r\n---\r\n# Report\r\nKeep it clear.\r\n---\r\n"
	d, err := Parse("report-skill", raw)
	if err != nil {
		t.Fatal(err)
	}
	if d.Info.Name != "report-skill" || d.Info.Description != "Create clear reports from supplied data." || d.License != "MIT" || d.Compatibility != "Local input only" || d.Metadata["version"] != "1.0" || d.AllowedTools != "Read Bash(git:*)" || d.Body != "# Report\r\nKeep it clear.\r\n---\r\n" {
		t.Fatalf("unexpected document: %+v", d)
	}
	sum := sha256.Sum256([]byte(raw))
	if d.Info.Revision != hex.EncodeToString(sum[:]) {
		t.Fatal("wrong revision")
	}
	empty, err := Parse("simple", "---\nname: simple\ndescription: A valid empty body\n---")
	if err != nil || empty.Body != "" {
		t.Fatal(empty, err)
	}
}

func TestParseRejections(t *testing.T) {
	for _, tc := range []struct {
		name, dir, raw string
		want           error
	}{
		{"bad-dir", "../escape", skill("escape", "x"), ErrFormat},
		{"double-hyphen", "a--b", skill("a--b", "x"), ErrFormat},
		{"uppercase", "Example", skill("Example", "x"), ErrFormat},
		{"name-mismatch", "a", skill("b", "x"), ErrFormat},
		{"missing-fence", "a", "name: a\ndescription: x", ErrFormat},
		{"missing-close", "a", "---\nname: a\ndescription: x", ErrFormat},
		{"missing-description", "a", "---\nname: a\n---\n", ErrFormat},
		{"duplicate-key", "a", "---\nname: a\nname: a\ndescription: x\n---\n", ErrFormat},
		{"unknown-key", "a", "---\nname: a\ndescription: x\nrun: true\n---\n", ErrFormat},
		{"coercion", "a", "---\nname: a\ndescription: 42\n---\n", ErrFormat},
		{"empty-description", "a", "---\nname: a\ndescription: '  '\n---\n", ErrFormat},
		{"description-limit", "a", "---\nname: a\ndescription: " + strings.Repeat("é", 1025) + "\n---\n", ErrFormat},
		{"anchor", "a", "---\nname: a\ndescription: &d text\n---\n", ErrFormat},
		{"alias", "a", "---\nname: a\ndescription: &d text\nmetadata: {k: *d}\n---\n", ErrFormat},
		{"custom-tag", "a", "---\nname: a\ndescription: !custom text\n---\n", ErrFormat},
		{"metadata-duplicate", "a", "---\nname: a\ndescription: x\nmetadata: {k: one, k: two}\n---\n", ErrFormat},
		{"metadata-numeric", "a", "---\nname: a\ndescription: x\nmetadata: {version: 1}\n---\n", ErrFormat},
		{"metadata-sequence", "a", "---\nname: a\ndescription: x\nmetadata: [one,two]\n---\n", ErrFormat},
		{"allowed-tools-list", "a", "---\nname: a\ndescription: x\nallowed-tools: [Read,Bash]\n---\n", ErrFormat},
		{"bad-compatibility", "a", "---\nname: a\ndescription: x\ncompatibility: ''\n---\n", ErrFormat},
		{"escaped-control", "a", "---\nname: a\ndescription: \"bad\\x00\"\n---\n", ErrFormat},
		{"invalid-yaml", "a", "---\nname: a\ndescription: [\n---\n", ErrFormat},
		{"invalid-utf8", "a", skill("a", string([]byte{0xff})), ErrFormat},
		{"nul", "a", skill("a", "bad\x00"), ErrFormat},
		{"file-budget", "a", skill("a", strings.Repeat("x", maxFileBytes)), ErrLimit},
		{"header-budget", "a", "---\n# " + strings.Repeat("x", maxHeaderBytes) + "\nname: a\ndescription: x\n---\n", ErrLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.dir, tc.raw); !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
		})
	}
}

func TestCatalogSnapshotAndReview(t *testing.T) {
	root := t.TempDir()
	raw := "---\nname: alpha\ndescription: Alpha\nmetadata: {version: '1'}\nallowed-tools: Bash Read\n---\nOriginal body\n"
	writeSkill(t, root, "zeta", skill("zeta", "Zeta body"))
	writeSkill(t, root, "alpha", raw)
	writeSkill(t, root, "INVALID", skill("bad", "ignored"))
	if err := os.Mkdir(filepath.Join(root, "not-a-skill"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "alpha", "scripts"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "alpha", "scripts", "fixture.sh"), []byte("fixture, never read or executed"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(context.Background(), root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	list := c.List()
	if len(list) != 2 || list[0].Name != "alpha" || list[1].Name != "zeta" {
		t.Fatal(list)
	}
	b, err := json.Marshal(list)
	if err != nil || strings.Contains(string(b), "Original body") || strings.Contains(string(b), "allowed_tools") {
		t.Fatal(string(b), err)
	}
	list[0].Name = "changed"
	d, err := c.Inspect("alpha")
	if err != nil || d.Body != "Original body\n" || d.AllowedTools != "Bash Read" {
		t.Fatal(d, err)
	}
	d.Metadata["version"] = "modified"
	d2, err := c.Inspect("alpha")
	if err != nil || d2.Metadata["version"] != "1" {
		t.Fatal(d2, err)
	}
	if _, err = c.Activate("alpha", ""); !errors.Is(err, ErrRevision) {
		t.Fatal(err)
	}
	if _, err = c.Activate("alpha", c.List()[1].Revision); !errors.Is(err, ErrRevision) {
		t.Fatal(err)
	}
	if _, err = c.Inspect("../alpha"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err = c.Activate("missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	writeSkill(t, root, "alpha", skill("alpha", "Changed body"))
	fresh, err := Load(context.Background(), root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fresh.Activate("alpha", d.Info.Revision); !errors.Is(err, ErrRevision) {
		t.Fatal(err)
	}
	a, err := c.Activate("alpha", d.Info.Revision)
	if err != nil || a.Body != "Original body\n" || a.Info != d.Info {
		t.Fatal(a, err)
	}
}

func TestCatalogBoundsAndMalformed(t *testing.T) {
	ctx := context.Background()
	for _, cfg := range []Config{{MaxSkills: -1}, {MaxSkills: maxSkills + 1}, {MaxFileBytes: -1}, {MaxFileBytes: maxFileBytes + 1}} {
		if _, err := Load(ctx, t.TempDir(), cfg); !errors.Is(err, ErrConfig) {
			t.Fatal(err)
		}
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, err := Load(canceled, t.TempDir(), Config{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	t.Run("count", func(t *testing.T) {
		root := t.TempDir()
		writeSkill(t, root, "one", skill("one", "x"))
		writeSkill(t, root, "two", skill("two", "x"))
		if c, err := Load(ctx, root, Config{MaxSkills: 1}); c != nil || !errors.Is(err, ErrLimit) {
			t.Fatal(c, err)
		}
	})
	t.Run("file", func(t *testing.T) {
		root := t.TempDir()
		writeSkill(t, root, "one", skill("one", "x"))
		if c, err := Load(ctx, root, Config{MaxFileBytes: 16}); c != nil || !errors.Is(err, ErrLimit) {
			t.Fatal(c, err)
		}
	})
	t.Run("aggregate", func(t *testing.T) {
		root := t.TempDir()
		for i := 0; i < 18; i++ {
			n := fmt.Sprintf("skill-%02d", i)
			writeSkill(t, root, n, skill(n, strings.Repeat("x", 60<<10)))
		}
		if c, err := Load(ctx, root, Config{}); c != nil || !errors.Is(err, ErrLimit) {
			t.Fatal(c, err)
		}
	})
	t.Run("root-entries", func(t *testing.T) {
		root := t.TempDir()
		for i := 0; i < maxRootEntries+1; i++ {
			if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("directory-%03d", i)), 0700); err != nil {
				t.Fatal(err)
			}
		}
		if c, err := Load(ctx, root, Config{}); c != nil || !errors.Is(err, ErrLimit) {
			t.Fatal(c, err)
		}
	})
	t.Run("malformed", func(t *testing.T) {
		root := t.TempDir()
		writeSkill(t, root, "one", skill("one", "valid"))
		writeSkill(t, root, "two", "not a skill")
		if c, err := Load(ctx, root, Config{}); c != nil || !errors.Is(err, ErrFormat) {
			t.Fatal(c, err)
		}
	})
}

func TestCatalogSymlinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	writeSkill(t, outside, "linked", skill("linked", "outside"))
	if err := os.Symlink(filepath.Join(outside, "linked"), filepath.Join(root, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	c, err := Load(context.Background(), root, Config{})
	if err != nil || len(c.List()) != 0 {
		t.Fatal(c, err)
	}
	if err = os.Mkdir(filepath.Join(root, "local"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(outside, "linked", "SKILL.md"), filepath.Join(root, "local", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if c, err = Load(context.Background(), root, Config{}); c != nil || !errors.Is(err, ErrRead) {
		t.Fatal(c, err)
	}
}

type testModel func(context.Context, agent.ModelRequest, func(string) error) (agent.ModelResponse, error)

func (f testModel) Complete(ctx context.Context, r agent.ModelRequest, e func(string) error) (agent.ModelResponse, error) {
	return f(ctx, r, e)
}

func TestExplicitCallerActivationDoesNotGrantTools(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "example", "---\nname: example\ndescription: A fixture\nallowed-tools: Bash Read\n---\nReviewed instructions")
	c, err := Load(context.Background(), root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.Inspect("example")
	if err != nil {
		t.Fatal(err)
	}
	active, err := c.Activate("example", d.Info.Revision)
	if err != nil {
		t.Fatal(err)
	}
	a, err := agent.New(agent.Config{Model: testModel(func(_ context.Context, r agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
		if len(r.Tools) != 0 || len(r.Messages) != 2 || r.Messages[0].Role != agent.RoleSystem || r.Messages[0].Text != active.Body || r.Messages[1].Text != "fixture task" {
			t.Fatal("unexpected authority or context", r)
		}
		return agent.ModelResponse{Text: "done"}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	result, err := a.Run(context.Background(), agent.Request{Prompt: "fixture task", History: []agent.Message{{Role: agent.RoleSystem, Text: active.Body}}})
	if err != nil || result.Text != "done" || result.ToolCalls != 0 {
		t.Fatal(result, err)
	}
}
