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

const module = "github.com/commandoperator/cmdop-go-agent"

var productionEdges = map[string][]string{
	".":                             {"internal/nativepayload", "internal/toolcall"},
	"context":                       {"."},
	"mcp":                           {"."},
	"providers/anthropic":           {".", "internal/providerio"},
	"providers/gemini":              {".", "internal/providerio"},
	"providers/openai":              {".", "internal/providerio"},
	"session":                       {".", "session/internal/recordcodec", "session/internal/sqlitefile"},
	"session/internal/recordcodec":  {"."},
	"session/internal/sqlitefile":   {},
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

func TestProductionDependencies(t *testing.T) {
	root := filepath.Join("..", "..")
	seen := make(map[string]bool)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if path != root && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "dev" || entry.Name() == "vendor" || entry.Name() == "bin" || entry.Name() == "dist") {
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
		return from != "." || !strings.Contains(first, ".")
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
	} {
		if got := allowedImport(tc.from, tc.path); got != tc.want {
			t.Errorf("%s -> %s: got %v want %v", tc.from, tc.path, got, tc.want)
		}
	}
}
