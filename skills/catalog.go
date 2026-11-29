package skills

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/commandoperator/cmdop-go-harness/workspace"
)

const (
	defaultSkills    = 64
	maxSkills        = 128
	defaultFileBytes = 64 << 10
	maxCatalogBytes  = 1 << 20
	maxRootEntries   = 200
)

// Config bounds one local catalog. Zero selects 64 skills and 64 KiB per
// document. Hard ceilings are 128 skills, 128 KiB/file and 1 MiB accepted
// raw document bytes in total.
type Config struct {
	MaxSkills    int
	MaxFileBytes int
}

// Catalog is an immutable collection of locally read snapshots. It owns no
// open filesystem handle and is safe for concurrent reads. It is not a live
// directory view or an authority registry.
type Catalog struct {
	list []Info
	docs map[string]Document
}

// Load reads only SKILL.md in direct, valid-name child directories of an
// explicitly selected root. Missing documents and non-candidates are
// skipped. A malformed candidate, unreadable visible entry or exceeded
// bound fails without returning a partial catalog.
func Load(ctx context.Context, directory string, cfg Config) (*Catalog, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.MaxSkills == 0 {
		cfg.MaxSkills = defaultSkills
	}
	if cfg.MaxFileBytes == 0 {
		cfg.MaxFileBytes = defaultFileBytes
	}
	if directory == "" || cfg.MaxSkills < 1 || cfg.MaxSkills > maxSkills ||
		cfg.MaxFileBytes < 1 || cfg.MaxFileBytes > maxFileBytes {
		return nil, ErrConfig
	}
	w, err := workspace.Open(directory, workspace.Config{MaxFileBytes: cfg.MaxFileBytes})
	if err != nil {
		return nil, ErrRead
	}
	defer w.Close()
	list, err := w.List(ctx, workspace.ListOptions{Limit: maxRootEntries})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || list.Stats.SkippedUnreadable > 0 {
		return nil, ErrRead
	}
	if list.Stats.Truncated {
		return nil, ErrLimit
	}
	c := &Catalog{list: make([]Info, 0), docs: make(map[string]Document)}
	total := 0
	for _, entry := range list.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry.Kind != "directory" || !validName(entry.Path) {
			continue
		}
		snap, err := w.Read(ctx, entry.Path+"/SKILL.md")
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, workspace.ErrMissing) {
			continue
		}
		if err != nil {
			kind := ErrRead
			if errors.Is(err, workspace.ErrTooLarge) {
				kind = ErrLimit
			} else if errors.Is(err, workspace.ErrText) {
				kind = ErrFormat
			}
			return nil, fmt.Errorf("%w: %s", kind, entry.Path)
		}
		if len(c.list) == cfg.MaxSkills || len(snap.Content) > maxCatalogBytes-total {
			return nil, ErrLimit
		}
		doc, err := Parse(entry.Path, snap.Content)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", err, entry.Path)
		}
		total += len(snap.Content)
		c.docs[doc.Info.Name] = doc
		c.list = append(c.list, doc.Info)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c, nil
}

// List returns only names, descriptions and revisions in directory order.
func (c *Catalog) List() []Info {
	if c == nil {
		return nil
	}
	return append([]Info{}, c.list...)
}

// Inspect returns a copy of the parsed document for explicit caller review.
func (c *Catalog) Inspect(name string) (Document, error) {
	if c == nil {
		return Document{}, ErrNotFound
	}
	d, ok := c.docs[name]
	if !ok {
		return Document{}, ErrNotFound
	}
	d.Metadata = maps.Clone(d.Metadata)
	return d, nil
}

// Activate returns the exact snapshotted body only for a matching reviewed
// revision. The digest is content identity, not permission or trust. No
// filesystem read, model request, tool registration or execution occurs.
func (c *Catalog) Activate(name, revision string) (Activation, error) {
	if c == nil {
		return Activation{}, ErrNotFound
	}
	d, ok := c.docs[name]
	if !ok {
		return Activation{}, ErrNotFound
	}
	if revision == "" || revision != d.Info.Revision {
		return Activation{}, ErrRevision
	}
	return Activation{Info: d.Info, Body: d.Body}, nil
}
