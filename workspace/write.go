package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/commandoperator/cmdop-go-harness/workspace/internal/textedit"
)

// Create publishes new content without overwriting any existing entry.
// Its parent directory must already exist.
func (w *Workspace) Create(ctx context.Context, name, content string) (Mutation, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.check(ctx, name, true)
	if err != nil {
		return Mutation{}, err
	}
	if err = w.validText(content); err != nil {
		return Mutation{}, err
	}
	if _, err = w.root.Lstat(n); err == nil {
		return Mutation{}, ErrExists
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return Mutation{}, fsError(err)
	}
	return w.publish(ctx, name, n, content, 0600, true, "")
}

// Replace overwrites a complete file only if its current raw bytes match
// revision. This is not an atomic compare-and-swap against external writers.
func (w *Workspace) Replace(ctx context.Context, name, revision, content string) (Mutation, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.check(ctx, name, true)
	if err != nil {
		return Mutation{}, err
	}
	if err = w.validText(content); err != nil {
		return Mutation{}, err
	}
	old, info, err := w.read(ctx, n)
	if err != nil {
		return Mutation{}, err
	}
	if !textedit.ValidRevision(revision) || textedit.Digest(old) != revision {
		return Mutation{}, ErrRevision
	}
	return w.publish(ctx, name, n, content, info.Mode().Perm(), false, revision)
}

// Edit replaces one exact occurrence, refusing ambiguous or mid-indentation
// anchors. It never performs automatic whitespace normalization.
func (w *Workspace) Edit(ctx context.Context, name, revision, oldText, newText string) (Mutation, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.check(ctx, name, true)
	if err != nil {
		return Mutation{}, err
	}
	if err = w.validText(oldText); err != nil {
		return Mutation{}, err
	}
	if err = w.validText(newText); err != nil {
		return Mutation{}, err
	}
	old, info, err := w.read(ctx, n)
	if err != nil {
		return Mutation{}, err
	}
	if !textedit.ValidRevision(revision) || textedit.Digest(old) != revision {
		return Mutation{}, ErrRevision
	}
	next, err := textedit.Edit(old, oldText, newText, w.maxBytes)
	if err != nil {
		return Mutation{}, textError(err)
	}
	return w.publish(ctx, name, n, next, info.Mode().Perm(), false, revision)
}

func (w *Workspace) publish(ctx context.Context, name, n, content string, mode fs.FileMode, create bool, revision string) (result Mutation, err error) {
	if e := ctx.Err(); e != nil {
		return result, e
	}
	var token [16]byte
	if _, e := rand.Read(token[:]); e != nil {
		return result, ErrIO
	}
	tmp := filepath.Join(filepath.Dir(n), tempPrefix+hex.EncodeToString(token[:]))
	f, e := w.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return result, fsError(e)
	}
	published := false
	defer func() {
		e := w.root.Remove(tmp)
		if e != nil && !errors.Is(e, fs.ErrNotExist) && published {
			result.CleanupPending = true
		}
	}()
	// Apply permissions via the opened descriptor, not a path-based chmod.
	if _, e = f.WriteString(content); e == nil {
		e = f.Chmod(mode)
	}
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil || closeErr != nil {
		return result, ErrIO
	}
	if e = w.checkParents(n); e != nil {
		return result, e
	}
	if !create {
		current, _, e := w.read(ctx, n)
		if e != nil {
			return result, e
		}
		if textedit.Digest(current) != revision {
			return result, ErrRevision
		}
	}
	if e = ctx.Err(); e != nil {
		return result, e
	}
	if create {
		// Link publishes a fully written file without a clobber window.
		// Do not fall back to an overwrite on unsupported filesystems.
		e = w.root.Link(tmp, n)
	} else {
		e = w.root.Rename(tmp, n)
	}
	if e != nil {
		return result, fsError(e)
	}
	published = true
	// Cancellation after publication must not turn a committed effect into
	// a claim that nothing happened.
	return mutation(name, content), nil
}

func mutation(name, content string) Mutation {
	return Mutation{Path: path.Clean(name), Revision: textedit.Digest(content), Bytes: len(content)}
}
