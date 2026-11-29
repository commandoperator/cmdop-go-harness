package workspace

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/commandoperator/cmdop-go-harness/workspace/internal/pathpolicy"
)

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

// localName maps the private name policy to the public sentinel.
func localName(name string) (string, error) {
	n, err := pathpolicy.LocalName(name)
	if err != nil {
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
