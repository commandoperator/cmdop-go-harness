// Package workspace provides opt-in, bounded text-file operations in a
// caller-selected directory. It is not an operating-system sandbox.
package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	defaultMaxBytes = 48 << 10
	maxAllowedBytes = 1 << 20
	tempPrefix      = ".agent-workspace-tmp-"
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

func fsError(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ErrMissing
	case errors.Is(err, fs.ErrExist):
		return ErrExists
	default:
		return ErrIO
	}
}

// localName accepts portable, slash-separated relative names. Name filters are
// defense in depth, not detection of secrets inside arbitrary file contents.
func localName(name string) (string, error) {
	if !fs.ValidPath(name) || name == "." || len(name) > 1024 || strings.ContainsAny(name, "\\:") {
		return "", ErrPath
	}
	parts := strings.Split(name, "/")
	if len(parts) > 64 {
		return "", ErrPath
	}
	for _, p := range parts {
		if len(p) > 255 || strings.HasSuffix(p, ".") || strings.HasSuffix(p, " ") || strings.IndexFunc(p, unicode.IsControl) >= 0 {
			return "", ErrPath
		}
		fold := strings.ToLower(p)
		if fold == ".git" || fold == ".ssh" || fold == ".aws" || fold == ".env" || strings.HasPrefix(fold, ".env.") || strings.HasPrefix(fold, tempPrefix) {
			return "", ErrPath
		}
	}
	n, err := filepath.Localize(name)
	if err != nil || !filepath.IsLocal(n) {
		return "", ErrPath
	}
	return n, nil
}

// checkParents refuses symlink components in the observed tree. Rooted I/O
// remains the traversal boundary if a directory changes concurrently.
func (w *Workspace) checkParents(name string) error {
	parent := filepath.Dir(name)
	if parent == "." {
		return nil
	}
	current := ""
	for _, part := range strings.Split(parent, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := w.root.Lstat(current)
		if err != nil {
			return fsError(err)
		}
		if !info.IsDir() {
			return ErrNotRegular
		}
	}
	return nil
}

func (w *Workspace) check(ctx context.Context, name string, write bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if w.root == nil {
		return "", ErrClosed
	}
	if write && !w.writable {
		return "", ErrReadOnly
	}
	n, err := localName(name)
	if err != nil {
		return "", err
	}
	if err = w.checkParents(n); err != nil {
		return "", err
	}
	return n, nil
}

func (w *Workspace) validText(s string) error {
	if len(s) > w.maxBytes {
		return ErrTooLarge
	}
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return ErrText
	}
	return nil
}
func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
func validRevision(s string) bool {
	if len(s) != 64 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (w *Workspace) read(ctx context.Context, n string) (string, fs.FileInfo, error) {
	info, err := w.root.Lstat(n)
	if err != nil {
		return "", nil, fsError(err)
	}
	if !info.Mode().IsRegular() {
		return "", nil, ErrNotRegular
	}
	if info.Size() > int64(w.maxBytes) {
		return "", nil, ErrTooLarge
	}
	f, err := w.root.Open(n)
	if err != nil {
		return "", nil, fsError(err)
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil {
		return "", nil, ErrIO
	}
	if !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
		return "", nil, ErrNotRegular
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(w.maxBytes)+1))
	if err != nil {
		return "", nil, ErrIO
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	s := string(b)
	if err := w.validText(s); err != nil {
		return "", nil, err
	}
	return s, actual, nil
}

// Read returns the entire file or an error. It never issues a revision for
// partial, oversized, invalid UTF-8 or binary content.
func (w *Workspace) Read(ctx context.Context, name string) (Snapshot, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.check(ctx, name, false)
	if err != nil {
		return Snapshot{}, err
	}
	s, _, err := w.read(ctx, n)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Path: name, Content: s, Revision: digest(s)}, nil
}

func mutation(name, content string) Mutation {
	return Mutation{Path: path.Clean(name), Revision: digest(content), Bytes: len(content)}
}
