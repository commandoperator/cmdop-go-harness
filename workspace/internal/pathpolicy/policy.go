// Package pathpolicy validates portable relative names and restricted glob
// syntax. It neither opens files nor grants filesystem authority.
package pathpolicy

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
)

const TempPrefix = ".agent-workspace-tmp-"

var ErrPath = errors.New("pathpolicy: invalid or excluded name")

// LocalName accepts portable, slash-separated relative names. Name filters are
// defense in depth, not detection of secrets inside arbitrary file contents.
func LocalName(name string) (string, error) {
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
		if fold == ".git" || fold == ".ssh" || fold == ".aws" || fold == ".env" || strings.HasPrefix(fold, ".env.") || strings.HasPrefix(fold, TempPrefix) {
			return "", ErrPath
		}
	}
	n, err := filepath.Localize(name)
	if err != nil || !filepath.IsLocal(n) {
		return "", ErrPath
	}
	return n, nil
}

// ValidGlob validates the workspace's bounded subset of upstream glob syntax.
func ValidGlob(glob string) bool {
	// Restrict recursive/backtracking complexity. Use the upstream matcher,
	// not a new glob grammar; braces and escaping are outside this subset.
	if len(glob) > 256 || !fs.ValidPath(glob) || glob == "." || strings.ContainsAny(glob, "\\:{}") ||
		!utf8.ValidString(glob) || strings.IndexFunc(glob, unicode.IsControl) >= 0 ||
		!doublestar.ValidatePattern(glob) {
		return false
	}
	recursive := 0
	for _, component := range strings.Split(glob, "/") {
		if component == "**" {
			recursive++
			continue
		}
		if strings.Contains(component, "**") || strings.Count(component, "*") > 2 {
			return false
		}
	}
	if recursive > 1 || strings.Count(glob, "*") > 8 {
		return false
	}
	return true
}
