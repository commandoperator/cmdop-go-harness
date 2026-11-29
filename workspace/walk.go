package workspace

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"sort"
)

// discoveryVisitor receives only names accepted by localName and observed
// regular files/directories. No pattern is ever used as a filesystem path.
type discoveryVisitor func(name, relative, local string, info fs.FileInfo) error

func (w *Workspace) discover(ctx context.Context, dir string, recursive bool, stats *DiscoveryStats, visit discoveryVisitor) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.root == nil {
		return ErrClosed
	}
	n := dir
	if dir != "." {
		var err error
		n, err = w.check(ctx, dir, false)
		if err != nil {
			return err
		}
	}
	info, err := w.root.Lstat(n)
	if err != nil {
		return fsError(err)
	}
	if !info.IsDir() {
		return ErrNotRegular
	}
	return w.walkDirectory(ctx, dir, "", n, info, recursive, 0, stats, visit)
}

func (w *Workspace) walkDirectory(ctx context.Context, name, relative, local string, info fs.FileInfo, recursive bool, depth int, stats *DiscoveryStats, visit discoveryVisitor) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > maxDiscoveryDepth {
		return stats.stop("depth_limit")
	}
	entries, err := w.directoryEntries(ctx, local, info, stats)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errDiscoveryStop) {
			return err
		}
		if depth == 0 {
			return err
		}
		stats.SkippedUnreadable++
		return nil
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		child := entry.Name()
		rel := child
		if relative != "" {
			rel = relative + "/" + child
		}
		full := child
		if name != "." {
			full = name + "/" + child
		}
		n, err := localName(full)
		if err != nil {
			stats.SkippedExcluded++
			continue
		}
		// Check observed types, then recheck via the rooted handle.
		if entry.Type()&fs.ModeSymlink != 0 {
			stats.SkippedSpecial++
			continue
		}
		if err = w.checkParents(n); err != nil {
			stats.SkippedUnreadable++
			continue
		}
		ci, err := w.root.Lstat(n)
		if err != nil {
			stats.SkippedUnreadable++
			continue
		}
		if !ci.IsDir() && !ci.Mode().IsRegular() {
			stats.SkippedSpecial++
			continue
		}
		if err := visit(full, rel, n, ci); err != nil {
			return err
		}
		if recursive && ci.IsDir() {
			if err := w.walkDirectory(ctx, full, rel, n, ci, true, depth+1, stats, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

// Read only a bounded number of entries, then sort. Unlike fs.WalkDir this
// never allocates a complete unbounded directory. If the directory exceeds
// the remaining budget, omit that directory's unsorted partial listing.
func (w *Workspace) directoryEntries(ctx context.Context, name string, observed fs.FileInfo, stats *DiscoveryStats) ([]fs.DirEntry, error) {
	if err := w.checkParents(name); err != nil {
		return nil, err
	}
	f, err := w.root.Open(name)
	if err != nil {
		return nil, fsError(err)
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil {
		return nil, ErrIO
	}
	if !actual.IsDir() || !os.SameFile(observed, actual) {
		return nil, ErrNotRegular
	}
	var entries []fs.DirEntry
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := min(128, maxDiscoveryEntries-stats.EntriesRead+1)
		if n <= 0 {
			return nil, stats.stop("entry_limit")
		}
		batch, e := f.ReadDir(n)
		stats.EntriesRead += len(batch)
		if stats.EntriesRead > maxDiscoveryEntries {
			return nil, stats.stop("entry_limit")
		}
		entries = append(entries, batch...)
		if e == io.EOF {
			break
		}
		if e != nil || len(batch) == 0 {
			return nil, ErrIO
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}
