package archtest

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/commandoperator/cmdop-go-harness"

var productionEdges = map[string][]string{
	".":                             {"internal/nativepayload", "internal/toolcall"},
	"context":                       {"."},
	"mcp":                           {"."},
	"providers/anthropic":           {".", "internal/providerio"},
	"providers/gemini":              {".", "internal/providerio"},
	"providers/openai":              {".", "internal/providerio"},
	"session":                       {".", "session/internal/recordcodec", "session/internal/sqlitefile"},
	"session/internal/recordcodec":  {"."},
	"session/internal/sqlitefile":   {"github.com/ncruces/go-sqlite3/driver"},
	"skills":                        {"workspace"},
	"subagents":                     {"."},
	"tools/verify":                  {"."},
	"workspace":                     {".", "workspace/internal/pathpolicy", "workspace/internal/textedit"},
	"workspace/internal/pathpolicy": {},
	"workspace/internal/textedit":   {},
	"internal/toolcall":             {},
	"internal/nativepayload":        {},
	"internal/providerio":           {},
}

// externalImports is an exact per-package allowlist of third-party Go
// import paths used by production code. A new SDK or storage dependency
// requires an explicit architecture review and an entry here.
var externalImports = map[string][]string{
	"context":             {"github.com/tiktoken-go/tokenizer"},
	"internal/providerio": {"github.com/anthropics/anthropic-sdk-go/v2/packages/ssestream"},
	"internal/toolcall":   {"github.com/santhosh-tekuri/jsonschema/v6"},
	"mcp":                 {"github.com/modelcontextprotocol/go-sdk/mcp"},
	"providers/anthropic": {
		"github.com/anthropics/anthropic-sdk-go/v2",
		"github.com/anthropics/anthropic-sdk-go/v2/option",
		"github.com/anthropics/anthropic-sdk-go/v2/packages/ssestream",
	},
	"providers/gemini": {"google.golang.org/genai"},
	"providers/openai": {
		"github.com/openai/openai-go/v3",
		"github.com/openai/openai-go/v3/option",
		"github.com/openai/openai-go/v3/packages/param",
		"github.com/openai/openai-go/v3/responses",
	},
	"session":                       {"github.com/ncruces/go-sqlite3", "github.com/pressly/goose/v3"},
	"session/internal/sqlitefile":   {"github.com/ncruces/go-sqlite3/driver", "github.com/ncruces/go-sqlite3/ext/fts5"},
	"skills":                        {"go.yaml.in/yaml/v4"},
	"workspace":                     {"github.com/bmatcuk/doublestar/v4"},
	"workspace/internal/pathpolicy": {"github.com/bmatcuk/doublestar/v4"},
}

func TestProductionDependencies(t *testing.T) {
	root := filepath.Join("..", "..")
	seen := make(map[string]bool)
	usedExternal := make(map[string]map[string]bool)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if path != root && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "dev" || entry.Name() == "vendor" || entry.Name() == "bin" || entry.Name() == "dist" || entry.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		dir, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		dir = filepath.ToSlash(dir)
		_, known := productionEdges[dir]
		example := strings.HasPrefix(dir, "examples/")
		if !known && !example {
			t.Errorf("package %q needs an explicit architecture decision", dir)
		}
		seen[dir] = true
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			name, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			if !allowedImport(dir, name) {
				t.Errorf("%s: dependency %q violates package boundary", path, name)
			}
			first, _, _ := strings.Cut(name, "/")
			if strings.Contains(first, ".") && !strings.HasPrefix(name, module) {
				if usedExternal[dir] == nil {
					usedExternal[dir] = make(map[string]bool)
				}
				usedExternal[dir][name] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for dir := range productionEdges {
		if !seen[dir] {
			t.Errorf("declared package %q not found", dir)
		}
	}
	for dir, imports := range externalImports {
		if !seen[dir] {
			t.Errorf("external import policy has unknown package %q", dir)
		}
		for _, name := range imports {
			if !usedExternal[dir][name] {
				t.Errorf("stale external import allowance: %s -> %s", dir, name)
			}
		}
	}
}

func allowedImport(from, name string) bool {
	target := ""
	switch {
	case name == module:
		target = "."
	case strings.HasPrefix(name, module+"/"):
		target = strings.TrimPrefix(name, module+"/")
	default:
		// Keep provider SDKs, schema engines and storage drivers off the root API.
		// Standard library import paths have no dot in their first component.
		first, _, _ := strings.Cut(name, "/")
		if !strings.Contains(first, ".") {
			return true
		}
		for _, allowed := range externalImports[from] {
			if name == allowed {
				return true
			}
		}
		return false
	}
	if strings.HasPrefix(from, "examples/") {
		_, known := productionEdges[target]
		return known && !strings.HasPrefix(target, "internal/") && !strings.Contains(target, "/internal/")
	}
	for _, allowed := range productionEdges[from] {
		if target == allowed {
			return true
		}
	}
	return false
}

func TestDependencyPolicy(t *testing.T) {
	for _, tc := range []struct {
		from, path string
		want       bool
	}{
		{".", "context", true},
		{".", "github.com/vendor/sdk", false},
		{".", module + "/internal/toolcall", true},
		{".", module + "/providers/openai", false},
		{"internal/toolcall", module, false},
		{"skills", module + "/workspace", true},
		{"skills", module + "/providers/openai", false},
		{"providers/openai", module + "/internal/providerio", true},
		{"examples/basic", module, true},
		{"examples/basic", module + "/internal/toolcall", false},
		{"examples/archive", module + "/session/internal/recordcodec", false},
		{"session", module + "/session/internal/sqlitefile", true},
		{"session/internal/recordcodec", module, true},
		{"session/internal/recordcodec", module + "/session", false},
		{"session/internal/sqlitefile", module, false},
		{"workspace", module + "/workspace/internal/pathpolicy", true},
		{"workspace", module + "/workspace/internal/textedit", true},
		{"workspace/internal/textedit", module + "/workspace", false},
		{"workspace/internal/pathpolicy", module, false},
		{"skills", module + "/workspace/internal/pathpolicy", false},
		{".", "github.com/tiktoken-go/tokenizer", false},
		{"context", "github.com/tiktoken-go/tokenizer", true},
		{"context", "github.com/openai/openai-go/v3/responses", false},
		{"providers/openai", "github.com/openai/openai-go/v3/responses", true},
		{"mcp", "github.com/modelcontextprotocol/go-sdk/mcp", true},
		{"providers/anthropic", "github.com/anthropics/anthropic-sdk-go/v2", true},
		{"session/internal/sqlitefile", "github.com/ncruces/go-sqlite3/driver", true},
		{"providers/openai", "github.com/anthropics/anthropic-sdk-go/v2/option", false},
		{"session", "github.com/pressly/goose/v3", true},
		{"session", "github.com/mattn/go-sqlite3", false},
		{"workspace/internal/pathpolicy", "github.com/bmatcuk/doublestar/v4", true},
		{"workspace/internal/textedit", "github.com/bmatcuk/doublestar/v4", false},
		{"examples/basic", "github.com/vendor/unreviewed-sdk", false},
		{"new/domain", module, false},
	} {
		if got := allowedImport(tc.from, tc.path); got != tc.want {
			t.Errorf("%s -> %s: got %v want %v", tc.from, tc.path, got, tc.want)
		}
	}
}
