// Package workspace provides opt-in, bounded text-file operations in a
// caller-selected directory. It is not an operating-system sandbox.
package workspace

import (
	"errors"
	"os"
	"sync"

	"github.com/commandoperator/cmdop-go-harness/workspace/internal/pathpolicy"
)

const (
	defaultMaxBytes = 48 << 10
	maxAllowedBytes = 1 << 20
	tempPrefix      = pathpolicy.TempPrefix
)

var (
	ErrPath       = errors.New("workspace: invalid or excluded relative path")
	ErrReadOnly   = errors.New("workspace: writes are not enabled")
	ErrNotRegular = errors.New("workspace: expected a regular file or directory")
	ErrTooLarge   = errors.New("workspace: file exceeds configured byte limit")
	ErrText       = errors.New("workspace: expected UTF-8 text without NUL bytes")
	ErrRevision   = errors.New("workspace: invalid or stale content revision; read the file again")
	ErrExists     = errors.New("workspace: target already exists")
	ErrMissing    = errors.New("workspace: file or parent directory not found")
	ErrIO         = errors.New("workspace: filesystem operation failed")
	ErrClosed     = errors.New("workspace: handle is closed")
	ErrMatch      = errors.New("workspace: edit requires a unique exact match with correct indentation")
	ErrLineEnding = errors.New("workspace: edit would change the existing line-ending convention")
)

// Config grants read access to one existing directory. Writes require opt-in.
// MaxFileBytes defaults to 48 KiB and may not exceed 1 MiB.
type Config struct {
	Writable     bool
	MaxFileBytes int
}

// Snapshot is a complete bounded read. Revision identifies the raw UTF-8 bytes.
type Snapshot struct {
	Path     string `json:"path"`
	Content  string `json:"content"`
	Revision string `json:"revision"`
}

// Mutation describes the committed filesystem effect. CleanupPending means
// publication succeeded but removal of a temporary entry failed.
type Mutation struct {
	Path           string `json:"path"`
	Revision       string `json:"revision"`
	Bytes          int    `json:"bytes"`
	CleanupPending bool   `json:"cleanup_pending,omitempty"`
}

// Workspace owns a rooted handle and serializes cooperating operations on it.
// Use a dedicated trusted directory. External writers, hard links and mounts
// are not isolated by this API.
type Workspace struct {
	mu       sync.Mutex
	root     *os.Root
	writable bool
	maxBytes int
}

// Open opens an existing caller-selected directory without creating it.
func Open(directory string, cfg Config) (*Workspace, error) {
	if directory == "" || cfg.MaxFileBytes < 0 || cfg.MaxFileBytes > maxAllowedBytes {
		return nil, ErrPath
	}
	if cfg.MaxFileBytes == 0 {
		cfg.MaxFileBytes = defaultMaxBytes
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, fsError(err)
	}
	return &Workspace{root: root, writable: cfg.Writable, maxBytes: cfg.MaxFileBytes}, nil
}

// Close releases the handle. It is safe to call more than once.
func (w *Workspace) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.root == nil {
		return nil
	}
	err := w.root.Close()
	w.root = nil
	if err != nil {
		return ErrIO
	}
	return nil
}
