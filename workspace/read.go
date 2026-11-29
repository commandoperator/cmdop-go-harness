package workspace

import (
	"context"
	"io"
	"io/fs"
	"os"

	"github.com/commandoperator/cmdop-go-harness/workspace/internal/textedit"
)

func (w *Workspace) validText(s string) error {
	return textError(textedit.Validate(s, w.maxBytes))
}

func textError(err error) error {
	switch err {
	case nil:
		return nil
	case textedit.ErrTooLarge:
		return ErrTooLarge
	case textedit.ErrText:
		return ErrText
	case textedit.ErrMatch:
		return ErrMatch
	case textedit.ErrLineEnding:
		return ErrLineEnding
	default:
		return ErrIO
	}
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
	return Snapshot{Path: name, Content: s, Revision: textedit.Digest(s)}, nil
}
