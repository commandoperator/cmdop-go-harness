package consumertest

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestExternalConsumerModule(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate consumer test")
	}
	moduleRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	fixtureDir := filepath.Join(filepath.Dir(thisFile), "testdata", "consumer")
	entries, err := os.ReadDir(fixtureDir)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	mainFound := false
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		source, err := os.ReadFile(filepath.Join(fixtureDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(source), moduleRoot+"/internal/") || strings.Contains(string(source), `"github.com/commandoperator/cmdop-go-harness/internal/`) {
			t.Fatalf("consumer fixture %s imports a private package", entry.Name())
		}
		if entry.Name() == "main.go" {
			mainFound = true
		}
		if err := os.WriteFile(filepath.Join(dir, entry.Name()), source, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !mainFound {
		t.Fatal("consumer fixture has no main.go")
	}
	goMod := "module example.com/cmdop-external-consumer\n\ngo 1.26.0\n\nrequire github.com/commandoperator/cmdop-go-harness v0.0.0\n\nreplace github.com/commandoperator/cmdop-go-harness => " + filepath.ToSlash(moduleRoot) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0600); err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(moduleRoot, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), sum, 0600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "run", "-mod=mod", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
		"GOWORK=off",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			t.Fatalf("external consumer timed out: %v\n%s", ctx.Err(), stderr.String())
		}
		t.Fatalf("external consumer failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "external consumer contract: PASS" {
		t.Fatalf("unexpected consumer output %q; stderr: %s", got, stderr.String())
	}
}
