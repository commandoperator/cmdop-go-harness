package verify

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// CommandConfig defines one fixed foreground command supplied by the caller,
// not the model. Authorize the executable AND the project (build hooks and
// test code can have arbitrary effects). No process sandbox is provided.
type CommandConfig struct {
	Executable string
	Dir        string
	Args       []string
	// Env is the explicit environment, not inherited from the host. Go may
	// add platform-required values (e.g. SYSTEMROOT on Windows).
	Env []string
}

// Command adapts os/exec to a CheckFunc. It neither invokes a shell
// implicitly nor resolves a program through PATH. Output is discarded, not
// put into model context. Cancellation targets the direct process, not all
// descendants; use an isolated caller backend for untrusted commands.
func Command(cfg CommandConfig) (CheckFunc, error) {
	if !filepath.IsAbs(cfg.Executable) || !filepath.IsAbs(cfg.Dir) ||
		len(cfg.Executable) > 4096 || len(cfg.Dir) > 4096 || strings.ContainsRune(cfg.Executable, 0) || strings.ContainsRune(cfg.Dir, 0) ||
		len(cfg.Args) > 256 || len(cfg.Env) > 256 {
		return nil, ErrConfig
	}
	total := 0
	for _, a := range cfg.Args {
		if strings.ContainsRune(a, 0) {
			return nil, ErrConfig
		}
		total += len(a)
		if total > 64<<10 {
			return nil, ErrConfig
		}
	}
	for _, e := range cfg.Env {
		key, _, ok := strings.Cut(e, "=")
		if !ok || key == "" || strings.ContainsRune(e, 0) {
			return nil, ErrConfig
		}
		total += len(e)
		if total > 64<<10 {
			return nil, ErrConfig
		}
	}
	args := append([]string(nil), cfg.Args...)
	env := append([]string{}, cfg.Env...)
	return func(ctx context.Context) (Outcome, error) {
		if err := ctx.Err(); err != nil {
			return Outcome{}, err
		}
		cmd := exec.CommandContext(ctx, cfg.Executable, args...)
		cmd.Dir = cfg.Dir
		cmd.Env = append([]string{}, env...)
		cmd.WaitDelay = time.Second
		err := cmd.Run()
		if ctx.Err() != nil {
			return Outcome{}, ctx.Err()
		}
		if err == nil {
			code := 0
			return Outcome{Passed: true, ExitCode: &code}, nil
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			code := exit.ExitCode()
			return Outcome{ExitCode: &code}, nil
		}
		// Raw exec errors can disclose local paths or environment details.
		return Outcome{}, errors.New("verify: command execution unavailable")
	}, nil
}
