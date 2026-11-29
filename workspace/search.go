package workspace

import (
	"context"
	"errors"
	"io/fs"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
)

const maxExcerptBytes = 512

// SearchOptions searches complete bounded UTF-8 files under Path. Glob is
// relative to Path; result paths are always workspace-relative.
type SearchOptions struct {
	Path  string `json:"path,omitempty"`
	Glob  string `json:"glob,omitempty"`
	Query string `json:"query"`
	Regex bool   `json:"regex,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// SearchMatch reports the first match on a line. ByteColumn is one-based,
// not a visual/rune column. Excerpt may be clipped around the match.
type SearchMatch struct {
	Path             string `json:"path"`
	Line             int    `json:"line"`
	ByteColumn       int    `json:"byte_column"`
	Excerpt          string `json:"excerpt"`
	ExcerptTruncated bool   `json:"excerpt_truncated,omitempty"`
}
type SearchResult struct {
	Matches []SearchMatch  `json:"matches"`
	Stats   DiscoveryStats `json:"stats"`
}

func searchMatcher(query string, regex bool) (func(string) int, error) {
	if len(query) == 0 || len(query) > 256 || !utf8.ValidString(query) || strings.ContainsAny(query, "\x00\r\n") {
		return nil, ErrQuery
	}
	if !regex {
		return func(line string) int { return strings.Index(line, query) }, nil
	}
	r, err := regexp.Compile(query)
	if err != nil {
		return nil, ErrQuery
	}
	return func(line string) int {
		i := r.FindStringIndex(line)
		if i == nil {
			return -1
		}
		return i[0]
	}, nil
}

// Search recursively searches matching regular text files without launching
// a process. Skipped and truncated coverage is explicit in the result.
func (w *Workspace) Search(ctx context.Context, opts SearchOptions) (SearchResult, error) {
	dir, glob, limit, err := discoveryOptions(opts.Path, opts.Glob, opts.Limit)
	if err != nil {
		return SearchResult{}, err
	}
	match, err := searchMatcher(opts.Query, opts.Regex)
	if err != nil {
		return SearchResult{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	result := SearchResult{Matches: []SearchMatch{}}
	stats := &result.Stats
	budget := resultBudget{limit: limit, stats: stats}
	err = w.discover(ctx, dir, true, stats, func(name, relative, local string, info fs.FileInfo) error {
		if !info.Mode().IsRegular() {
			return nil
		}
		ok, err := doublestar.Match(glob, relative)
		if err != nil {
			return ErrPattern
		}
		if !ok {
			return nil
		}
		if info.Size() > int64(w.maxBytes) {
			stats.SkippedOversized++
			return nil
		}
		// Reserve the existing read operation's maximum allocation, including
		// the extra byte used to detect growth. This remains bounded even if
		// a file changes size or a read fails.
		if stats.FilesExamined >= maxDiscoveryFiles {
			return stats.stop("file_limit")
		}
		reserve := w.maxBytes + 1
		if reserve > maxDiscoveryReadBytes-stats.ReadBudgetBytes {
			return stats.stop("read_limit")
		}
		stats.FilesExamined++
		stats.ReadBudgetBytes += reserve
		if err := w.checkParents(local); err != nil {
			stats.SkippedUnreadable++
			return nil
		}
		content, _, err := w.read(ctx, local)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			switch {
			case errors.Is(err, ErrTooLarge):
				stats.SkippedOversized++
			case errors.Is(err, ErrText):
				stats.SkippedNonText++
			case errors.Is(err, ErrNotRegular):
				stats.SkippedSpecial++
			default:
				stats.SkippedUnreadable++
			}
			return nil
		}
		remaining := content
		for lineNo := 1; remaining != ""; lineNo++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			line, rest, delimited := strings.Cut(remaining, "\n")
			remaining = rest
			if delimited {
				line = strings.TrimSuffix(line, "\r")
			}
			at := match(line)
			if at < 0 {
				continue
			}
			excerpt, clipped := lineExcerpt(line, at)
			item := SearchMatch{Path: name, Line: lineNo, ByteColumn: at + 1, Excerpt: excerpt, ExcerptTruncated: clipped}
			if err := budget.add(item); err != nil {
				return err
			}
			result.Matches = append(result.Matches, item)
		}
		return nil
	})
	if err != nil && !errors.Is(err, errDiscoveryStop) {
		return SearchResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return SearchResult{}, err
	}
	return result, nil
}
func lineExcerpt(line string, at int) (string, bool) {
	if len(line) <= maxExcerptBytes {
		return line, false
	}
	lo := max(0, at-128)
	// Match indexes point at byte offsets. Do not split UTF-8 characters.
	for lo > 0 && lo < len(line) && !utf8.RuneStart(line[lo]) {
		lo--
	}
	hi := min(len(line), lo+maxExcerptBytes)
	for hi > lo && hi < len(line) && !utf8.RuneStart(line[hi]) {
		hi--
	}
	return line[lo:hi], lo != 0 || hi != len(line)
}
