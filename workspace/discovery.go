package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/commandoperator/cmdop-go-harness/workspace/internal/pathpolicy"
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
	if !pathpolicy.ValidGlob(glob) {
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
