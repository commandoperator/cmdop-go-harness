package session

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	agent "github.com/commandoperator/cmdop-go-harness"
)

const (
	maxBackfillRecords  = 1024
	maxBackfillBytes    = 64 << 20
	maxSearchQueryBytes = 256
	maxSearchHits       = 100
	maxSnippetBytes     = 512
	searchTimeout       = 5 * time.Second
)

// migrateSearch runs inside Goose's versioned transaction. Both the index
// and its version are committed only after every old record validates.
func migrateSearch(ctx context.Context, tx *sql.Tx, format string) error {
	for _, q := range []string{
		"CREATE TABLE archive_search_documents (docid INTEGER PRIMARY KEY, conversation_id TEXT NOT NULL, ordinal INTEGER NOT NULL, UNIQUE(conversation_id,ordinal)) STRICT",
		"CREATE VIRTUAL TABLE archive_search USING fts5(body, tokenize='unicode61 remove_diacritics 2')",
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return storageError(ctx, err)
		}
	}
	after := ""
	total := 0
	for count := 0; ; count++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var id string
		var rev Revision
		var payload, sum []byte
		err := tx.QueryRowContext(ctx, `SELECT id,revision,
			CASE WHEN length(payload)<=? THEN payload ELSE NULL END,
			CASE WHEN length(checksum)=32 THEN checksum ELSE NULL END
			FROM conversations WHERE id>? ORDER BY id LIMIT 1`, maxRecordBytes, after).Scan(&id, &rev, &payload, &sum)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return storageError(ctx, err)
		}
		if !idPattern.MatchString(id) || !validRevision(rev) || len(payload) == 0 || len(sum) != 32 {
			return ErrCorrupt
		}
		if count >= maxBackfillRecords || len(payload) > maxBackfillBytes-total {
			return ErrLimit
		}
		total += len(payload)
		check := sha256.Sum256(payload)
		if !equalChecksum(sum, check[:]) {
			return ErrCorrupt
		}
		messages, _, err := decodeRecord(payload, format)
		if err != nil {
			return ErrCorrupt
		}
		if err = replaceSearch(ctx, tx, id, messages); err != nil {
			return err
		}
		after = id
	}
}

// Also catch a handle opened without search by this library version before
// another handle upgrades. Older library binaries cannot perform this check;
// callers must close all handles before migrating.
func (a *Archive) checkSearchMode(ctx context.Context, tx *sql.Tx) error {
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='archive_search_documents'").Scan(&n); err != nil {
		return storageError(ctx, err)
	}
	if (n == 1) != a.cfg.EnableSearch {
		return ErrIncompatible
	}
	return nil
}

func replaceSearch(ctx context.Context, tx *sql.Tx, id string, messages []agent.Message) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM archive_search WHERE rowid IN (SELECT docid FROM archive_search_documents WHERE conversation_id=?)", id); err != nil {
		return storageError(ctx, err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM archive_search_documents WHERE conversation_id=?", id); err != nil {
		return storageError(ctx, err)
	}
	for i, m := range messages {
		if err := ctx.Err(); err != nil {
			return err
		}
		if m.Role != agent.RoleUser && m.Role != agent.RoleAssistant {
			continue
		}
		// Never index native metadata, tool argument/result fields or
		// system instructions. Replace embedded NULs in the text copy.
		body := strings.ReplaceAll(m.Text, "\x00", " ")
		if strings.TrimSpace(body) == "" {
			continue
		}
		r, err := tx.ExecContext(ctx, "INSERT INTO archive_search_documents(conversation_id,ordinal) VALUES(?,?)", id, i)
		if err != nil {
			return storageError(ctx, err)
		}
		row, err := r.LastInsertId()
		if err != nil || row <= 0 {
			return ErrStorage
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO archive_search(rowid,body) VALUES(?,?)", row, body); err != nil {
			return storageError(ctx, err)
		}
	}
	return nil
}

// SearchHit identifies a visible message in an observed record revision.
// Snippet is display text, not an executable instruction or whole history.
type SearchHit struct {
	ID           string
	Revision     Revision
	MessageIndex int
	Snippet      string
}

type SearchResult struct {
	Hits []SearchHit
	More bool
}

// Search uses Unicode61 literal word/phrase matching in this opted-in
// archive. Query is not raw FTS syntax. It returns at most 100 message
// hits and does not load or run any conversation. A caller should compare
// Revision with the loaded record before relying on MessageIndex.
func (a *Archive) Search(ctx context.Context, query string, limit int) (SearchResult, error) {
	if err := ctx.Err(); err != nil {
		return SearchResult{}, err
	}
	if a == nil || a.db == nil {
		return SearchResult{}, ErrConfig
	}
	if !a.cfg.EnableSearch {
		return SearchResult{}, ErrSearchDisabled
	}
	if len(query) > maxSearchQueryBytes || !utf8.ValidString(query) || strings.IndexFunc(query, unicode.IsControl) >= 0 || strings.TrimSpace(query) == "" || limit < 0 || limit > maxSearchHits {
		return SearchResult{}, ErrConfig
	}
	if limit == 0 {
		limit = 20
	}
	phrase := "\"" + strings.ReplaceAll(strings.TrimSpace(query), "\"", "\"\"") + "\""
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	rows, err := a.db.QueryContext(ctx, `SELECT c.id,c.revision,d.ordinal,
		substr(snippet(archive_search,0,'','',' … ',16),1,512)
		FROM archive_search JOIN archive_search_documents d ON d.docid=archive_search.rowid
		JOIN conversations c ON c.id=d.conversation_id
		WHERE archive_search MATCH ?
		ORDER BY bm25(archive_search),c.id,d.ordinal LIMIT ?`, phrase, limit+1)
	if err != nil {
		return SearchResult{}, storageError(ctx, err)
	}
	defer rows.Close()
	out := SearchResult{Hits: make([]SearchHit, 0, limit)}
	for rows.Next() {
		var h SearchHit
		if err := rows.Scan(&h.ID, &h.Revision, &h.MessageIndex, &h.Snippet); err != nil {
			return SearchResult{}, storageError(ctx, err)
		}
		if !idPattern.MatchString(h.ID) || !validRevision(h.Revision) || h.MessageIndex < 0 || h.MessageIndex >= maxMessages || !utf8.ValidString(h.Snippet) {
			return SearchResult{}, ErrCorrupt
		}
		if len(out.Hits) == limit {
			out.More = true
			break
		}
		if len(h.Snippet) > maxSnippetBytes {
			n := maxSnippetBytes
			for n > 0 && !utf8.RuneStart(h.Snippet[n]) {
				n--
			}
			h.Snippet = h.Snippet[:n]
		}
		out.Hits = append(out.Hits, h)
	}
	if err := rows.Err(); err != nil {
		return SearchResult{}, storageError(ctx, err)
	}
	if err := ctx.Err(); err != nil {
		return SearchResult{}, err
	}
	return out, nil
}
