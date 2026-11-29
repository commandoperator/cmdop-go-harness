package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
	if !validRevision(revision) || digest(old) != revision {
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
	if !validRevision(revision) || digest(old) != revision {
		return Mutation{}, ErrRevision
	}
	if oldText == "" {
		return Mutation{}, ErrMatch
	}
	at := strings.Index(old, oldText)
	if at < 0 || strings.Contains(old[at+1:], oldText) {
		return Mutation{}, ErrMatch
	}
	lineStart := strings.LastIndexByte(old[:at], '\n') + 1
	if at > lineStart && strings.Trim(old[lineStart:at], " \t") == "" {
		return Mutation{}, ErrMatch
	}
	if len(old)-len(oldText)+len(newText) > w.maxBytes {
		return Mutation{}, ErrTooLarge
	}
	next := old[:at] + newText + old[at+len(oldText):]
	if err = w.validText(next); err != nil {
		return Mutation{}, err
	}
	if !preserveLineEndings(old, next) {
		return Mutation{}, ErrLineEnding
	}
	return w.publish(ctx, name, n, next, info.Mode().Perm(), false, revision)
}

func preserveLineEndings(old, next string) bool {
	// Preserve homogeneous LF or CRLF files; mixed/CR-only input is
	// deliberately not edited in this first text-only implementation.
	without := strings.ReplaceAll(old, "\r\n", "")
	if strings.ContainsRune(old, '\r') {
		if strings.ContainsAny(without, "\r\n") {
			return false
		}
		return !strings.ContainsAny(strings.ReplaceAll(next, "\r\n", ""), "\r\n")
	}
	return !strings.ContainsRune(next, '\r')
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
		if digest(current) != revision {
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
