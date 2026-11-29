package verify

import (
	"context"
	"errors"
	"fmt"
	agent "github.com/commandoperator/cmdop-go-harness"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCommandFixture(t *testing.T) {
	switch os.Getenv("VERIFY_FIXTURE_MODE") {
	case "pass":
		if os.Getenv("VERIFY_AMBIENT_SECRET") != "" {
			os.Exit(9)
		}
		fmt.Print(strings.Repeat("private-output", 1<<17))
		fmt.Fprint(os.Stderr, "private-error")
		os.Exit(0)
	case "fail":
		os.Exit(7)
	case "sleep":
		time.Sleep(5 * time.Second)
		os.Exit(0)
	}
}
func commandFixture(t *testing.T, mode string) CheckFunc {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"VERIFY_FIXTURE_MODE=" + mode}
	// The Go race runtime's default exit sleep would slow the subprocess test.
	env = append(env, "GORACE=atexit_sleep_ms=0")
	f, err := Command(CommandConfig{Executable: exe, Dir: t.TempDir(), Args: []string{"-test.run=^TestCommandFixture$"}, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	return f
}
func TestCommandOutcomes(t *testing.T) {
	t.Setenv("VERIFY_AMBIENT_SECRET", "fixture")
	s := makeSuite(t, Check{Name: "pass", Run: commandFixture(t, "pass")}, Check{Name: "fail", Run: commandFixture(t, "fail")}, Check{Name: "timeout", Timeout: 50 * time.Millisecond, Run: commandFixture(t, "sleep")})
	r, err := s.Verify(context.Background())
	if err != nil || len(r.Checks) != 3 || r.Checks[0].Status != agent.CheckPassed || r.Checks[1].Status != agent.CheckFailed || r.Checks[1].ExitCode == nil || *r.Checks[1].ExitCode != 7 || r.Checks[2].Status != agent.CheckTimedOut {
		t.Fatalf("%+v %v", r, err)
	}
}
func TestCommandConfigAndUnavailable(t *testing.T) {
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []CommandConfig{
		{Executable: "go", Dir: dir}, {Executable: exe, Dir: "."}, {Executable: exe, Dir: dir, Args: []string{"a\x00b"}},
		{Executable: exe, Dir: dir, Env: []string{"MISSING_EQUALS"}}, {Executable: exe, Dir: dir, Env: []string{"=bad"}},
	} {
		if _, err := Command(cfg); !errors.Is(err, ErrConfig) {
			t.Fatal("invalid command accepted")
		}
	}
	f, err := Command(CommandConfig{Executable: filepath.Join(dir, "missing"), Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f(context.Background())
	if err == nil || strings.Contains(err.Error(), dir) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = f(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
