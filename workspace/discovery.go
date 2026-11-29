package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
)

const (
	defaultDiscoveryLimit = 100
	maxDiscoveryResults   = 200
	maxDiscoveryEntries   = 4096
	maxDiscoveryDepth     = 32
	maxDiscoveryFiles     = 256
	maxDiscoveryReadBytes = 8 << 20
	discoveryJSONBudget   = 60 << 10
	// Leave space for result fields, counters, and stop reason.
	discoveryRecordBudget = discoveryJSONBudget - 2048
)

var (
	ErrPattern        = errors.New("workspace: invalid or excessive glob pattern")
	ErrDiscoveryLimit = errors.New("workspace: result limit must be between 1 and 200, or zero for default")
	ErrQuery          = errors.New("workspace: invalid or excessive search query")
	errDiscoveryStop  = errors.New("workspace: discovery budget reached")
)

// ListOptions selects a directory and an optional slash-separated glob
// relative to that directory. Empty Path means the workspace root.
type ListOptions struct {
	Path      string `json:"path,omitempty"`
	Glob      string `json:"glob,omitempty"`
	Recursive bool   `json:"recursive,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type Entry struct {
	Path  string `json:"path"`
	Kind  string `json:"kind"`
	Bytes int64  `json:"bytes,omitempty"`
}

// DiscoveryStats describes coverage, not a claim of a complete project index.
// EntriesRead includes excluded entries and at most one budget lookahead.
type DiscoveryStats struct {
	EntriesRead       int    `json:"entries_read"`
	FilesExamined     int    `json:"files_examined"`
	ReadBudgetBytes   int    `json:"read_budget_bytes"`
	SkippedExcluded   int    `json:"skipped_excluded"`
	SkippedSpecial    int    `json:"skipped_special"`
	SkippedUnreadable int    `json:"skipped_unreadable"`
	SkippedOversized  int    `json:"skipped_oversized"`
	SkippedNonText    int    `json:"skipped_non_text"`
	Truncated         bool   `json:"truncated"`
	StopReason        string `json:"stop_reason,omitempty"`
}

type ListResult struct {
	Entries []Entry        `json:"entries"`
	Stats   DiscoveryStats `json:"stats"`
}

func (s *DiscoveryStats) stop(reason string) error {
	s.Truncated = true
	s.StopReason = reason
	return errDiscoveryStop
}

type resultBudget struct {
	count, bytes, limit int
	stats               *DiscoveryStats
}

func (b *resultBudget) add(value any) error {
	if b.count >= b.limit {
		return b.stats.stop("result_limit")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return ErrIO
	}
	if len(raw)+1 > discoveryRecordBudget-b.bytes {
		return b.stats.stop("output_limit")
	}
	b.count++
	b.bytes += len(raw) + 1
	return nil
}

func discoveryOptions(dir, glob string, limit int) (string, string, int, error) {
	if dir == "" {
		dir = "."
	}
	if dir != "." {
		if _, err := localName(dir); err != nil {
			return "", "", 0, err
		}
	}
	if limit == 0 {
		limit = defaultDiscoveryLimit
	}
	if limit < 1 || limit > maxDiscoveryResults {
		return "", "", 0, ErrDiscoveryLimit
	}
	if glob == "" {
		glob = "**"
	}
	// Restrict recursive/backtracking complexity. Use the upstream matcher,
	// not a new glob grammar; braces and escaping are outside this subset.
	if len(glob) > 256 || !fs.ValidPath(glob) || glob == "." || strings.ContainsAny(glob, "\\:{}") ||
		!utf8.ValidString(glob) || strings.IndexFunc(glob, unicode.IsControl) >= 0 ||
		!doublestar.ValidatePattern(glob) {
		return "", "", 0, ErrPattern
	}
	recursive := 0
	for _, component := range strings.Split(glob, "/") {
		if component == "**" {
			recursive++
			continue
		}
		if strings.Contains(component, "**") || strings.Count(component, "*") > 2 {
			return "", "", 0, ErrPattern
		}
	}
	if recursive > 1 || strings.Count(glob, "*") > 8 {
		return "", "", 0, ErrPattern
	}
	return dir, glob, limit, nil
}

// List lists authorized regular files and directories, in sorted depth-first
// order for a stable tree. It does not follow observed symbolic links.
func (w *Workspace) List(ctx context.Context, opts ListOptions) (ListResult, error) {
	dir, glob, limit, err := discoveryOptions(opts.Path, opts.Glob, opts.Limit)
	if err != nil {
		return ListResult{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	result := ListResult{Entries: []Entry{}}
	budget := resultBudget{limit: limit, stats: &result.Stats}
	err = w.discover(ctx, dir, opts.Recursive, &result.Stats, func(name, relative, local string, info fs.FileInfo) error {
		ok, err := doublestar.Match(glob, relative)
		if err != nil {
			return ErrPattern
		}
		if !ok {
			return nil
		}
		item := Entry{Path: name, Kind: "file", Bytes: info.Size()}
		if info.IsDir() {
			item.Kind = "directory"
			item.Bytes = 0
		}
		if err := budget.add(item); err != nil {
			return err
		}
		result.Entries = append(result.Entries, item)
		return nil
	})
	if err != nil && !errors.Is(err, errDiscoveryStop) {
		return ListResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ListResult{}, err
	}
	return result, nil
}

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
