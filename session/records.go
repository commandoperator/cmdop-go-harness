package session

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"

	agent "github.com/commandoperator/cmdop-go-harness"
)

// SaveCompleted stores only a result explicitly supplied with its Run error.
// Empty expected creates; a nonempty expected conditionally replaces.
// If an operation returns an error, inspect the record before retrying:
// an interrupted caller cannot infer that a commit did not occur.
func (a *Archive) SaveCompleted(ctx context.Context, id string, expected Revision, r agent.Result, runErr error) (Revision, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if a == nil || a.db == nil || !idPattern.MatchString(id) || (expected != "" && !validRevision(expected)) {
		return "", ErrConfig
	}
	if runErr != nil || r.Steps <= 0 || len(r.Messages) < 2 || r.Text != r.Messages[len(r.Messages)-1].Text {
		return "", ErrIncomplete
	}
	payload, err := encodeRecord(r.Messages, r.Verification, a.cfg.NativeFormat)
	if err != nil {
		return "", err
	}
	rev, err := newRevision()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(payload)
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return "", storageError(ctx, err)
	}
	defer tx.Rollback()
	if err := a.checkSearchMode(ctx, tx); err != nil {
		return "", err
	}
	var res sql.Result
	if expected == "" {
		res, err = tx.ExecContext(ctx, "INSERT INTO conversations(id,revision,payload,checksum) VALUES(?,?,?,?) ON CONFLICT(id) DO NOTHING", id, rev, payload, sum[:])
	} else {
		res, err = tx.ExecContext(ctx, "UPDATE conversations SET revision=?,payload=?,checksum=? WHERE id=? AND revision=?", rev, payload, sum[:], id, expected)
	}
	if err != nil {
		return "", storageError(ctx, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return "", ErrStorage
	}
	if n != 1 {
		return "", ErrConflict
	}
	if a.cfg.EnableSearch {
		messages, _, err := decodeRecord(payload, a.cfg.NativeFormat)
		if err != nil {
			return "", ErrCorrupt
		}
		if err = replaceSearch(ctx, tx, id, messages); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", storageError(ctx, err)
	}
	return rev, nil
}

// Record contains a completed history. Loading it never executes tools.
type Record struct {
	ID           string
	Revision     Revision
	Messages     []agent.Message
	Verification *agent.VerificationReport
}

func (a *Archive) Load(ctx context.Context, id string) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if a == nil || a.db == nil || !idPattern.MatchString(id) {
		return Record{}, ErrConfig
	}
	var r Record
	var payload, sum []byte
	err := a.db.QueryRowContext(ctx, `SELECT revision,
		CASE WHEN length(payload)<=? THEN payload ELSE NULL END,
		CASE WHEN length(checksum)=32 THEN checksum ELSE NULL END
		FROM conversations WHERE id=?`, maxRecordBytes, id).Scan(&r.Revision, &payload, &sum)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, storageError(ctx, err)
	}
	if !validRevision(r.Revision) || len(payload) == 0 || len(sum) != 32 {
		return Record{}, ErrCorrupt
	}
	check := sha256.Sum256(payload)
	if !equalChecksum(sum, check[:]) {
		return Record{}, ErrCorrupt
	}
	messages, verification, err := decodeRecord(payload, a.cfg.NativeFormat)
	if err != nil {
		return Record{}, ErrCorrupt
	}
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	r.ID = id
	r.Messages = messages
	r.Verification = verification
	return r, nil
}

// Delete removes a record only if its revision matches. This is logical
// deletion, not secure erasure of old database pages, journals or backups.
func (a *Archive) Delete(ctx context.Context, id string, expected Revision) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a == nil || a.db == nil || !idPattern.MatchString(id) || !validRevision(expected) {
		return ErrConfig
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return storageError(ctx, err)
	}
	defer tx.Rollback()
	if err := a.checkSearchMode(ctx, tx); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, "DELETE FROM conversations WHERE id=? AND revision=?", id, expected)
	if err != nil {
		return storageError(ctx, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ErrStorage
	}
	if n != 1 {
		return ErrConflict
	}
	if a.cfg.EnableSearch {
		if err := replaceSearch(ctx, tx, id, nil); err != nil {
			return err
		}
	}
	return storageError(ctx, tx.Commit())
}

type Entry struct {
	ID       string
	Revision Revision
}
type Page struct {
	Entries []Entry
	Next    string // Pass as after to List; empty means no further page observed.
}

// List returns a bounded lexically ordered page of record identifiers.
// Multiple pages are not a transactionally frozen snapshot.
func (a *Archive) List(ctx context.Context, after string, limit int) (Page, error) {
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	if a == nil || a.db == nil || (after != "" && !idPattern.MatchString(after)) || limit < 0 || limit > 200 {
		return Page{}, ErrConfig
	}
	if limit == 0 {
		limit = 50
	}
	rows, err := a.db.QueryContext(ctx, "SELECT id,revision FROM conversations WHERE id>? ORDER BY id LIMIT ?", after, limit+1)
	if err != nil {
		return Page{}, storageError(ctx, err)
	}
	defer rows.Close()
	out := Page{Entries: make([]Entry, 0, limit)}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.Revision); err != nil {
			return Page{}, storageError(ctx, err)
		}
		if !idPattern.MatchString(e.ID) || !validRevision(e.Revision) {
			return Page{}, ErrCorrupt
		}
		if len(out.Entries) == limit {
			out.Next = out.Entries[limit-1].ID
			break
		}
		out.Entries = append(out.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return Page{}, storageError(ctx, err)
	}
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	return out, nil
}
