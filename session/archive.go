// Package session provides an explicit local archive of completed library
// conversations. It does not run a model or resume an interrupted operation.
package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	agent "github.com/commandoperator/cmdop-go-agent"
	"github.com/ncruces/go-sqlite3"
	sqlitedriver "github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/fts5"
	"github.com/pressly/goose/v3"
)

const (
	applicationID       = 0x474F4341
	baseSchemaVersion   = 1
	searchSchemaVersion = 2
	maxRecordBytes      = 16 << 20
	maxMessages         = 2048
	maxHistoryCalls     = 4096
)

var (
	ErrConfig         = errors.New("session: invalid archive configuration")
	ErrStorage        = errors.New("session: archive operation failed")
	ErrIncompatible   = errors.New("session: incompatible archive or context")
	ErrNotFound       = errors.New("session: record not found")
	ErrConflict       = errors.New("session: record revision conflict")
	ErrIncomplete     = errors.New("session: only successful completed results may be saved")
	ErrCorrupt        = errors.New("session: invalid stored record")
	ErrLimit          = errors.New("session: record or result limit exceeded")
	ErrBusy           = errors.New("session: archive is busy")
	ErrSearchDisabled = errors.New("session: archive search is disabled")
	idPattern         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
)

// Config binds an archive to a caller-selected, non-secret application
// context. NativeFormat is empty by default, which rejects native data.
// These labels are not an authentication or isolation mechanism.
type Config struct {
	Context      string
	NativeFormat string
	// EnableSearch opts into a persistent index of visible user/assistant text.
	// Once enabled, every open must use this option. No downgrade is provided.
	EnableSearch bool
}

// Archive owns its database/sql handle. Open and schema upgrades must be
// serialized by the caller. Already-open handles may compete for a revision.
type Archive struct {
	db  *sql.DB
	cfg Config
}

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Open opens a dedicated local SQLite archive. The parent directory and its
// contents must be trusted. It is not a filesystem sandbox or encrypted store.
func Open(ctx context.Context, path string, cfg Config) (*Archive, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !idPattern.MatchString(cfg.Context) || agent.ValidateHistory(nil, cfg.NativeFormat) != nil ||
		!filepath.IsAbs(path) || len(path) > 4096 || strings.ContainsRune(path, 0) {
		return nil, ErrConfig
	}
	path = filepath.Clean(path)
	p := filepath.ToSlash(path)
	if strings.HasPrefix(p, "//") {
		return nil, ErrConfig
	}
	if err := prepareFile(path); err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" && !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	q := u.Query()
	q.Set("mode", "rw")
	q.Set("_txlock", "immediate")
	q.Add("_pragma", "busy_timeout(500)")
	q.Add("_pragma", "synchronous(FULL)")
	q.Add("_pragma", "trusted_schema(OFF)")
	u.RawQuery = q.Encode()
	var db *sql.DB
	var err error
	if cfg.EnableSearch {
		db, err = sqlitedriver.Open(u.String(), fts5.Register)
	} else {
		db, err = sqlitedriver.Open(u.String())
	}
	if err != nil {
		return nil, storageError(ctx, err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ok := false
	defer func() {
		if !ok {
			_ = db.Close()
		}
	}()
	if err := identify(ctx, db); err != nil {
		return nil, err
	}
	var journal string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		return nil, storageError(ctx, err)
	}
	if journal != "delete" {
		return nil, ErrIncompatible
	}
	migrations, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return nil, ErrStorage
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations,
		goose.WithDisableGlobalRegistry(true), goose.WithTableName("archive_schema_version"), goose.WithLogger(goose.NopLogger()),
		goose.WithGoMigrations(goose.NewGoMigration(searchSchemaVersion, &goose.GoFunc{RunTx: func(ctx context.Context, tx *sql.Tx) error {
			return migrateSearch(ctx, tx, cfg.NativeFormat)
		}}, nil)))
	if err != nil {
		return nil, storageError(ctx, err)
	}
	version, err := provider.GetDBVersion(ctx)
	if err != nil {
		return nil, storageError(ctx, err)
	}
	if version < 0 || version > searchSchemaVersion || (version == searchSchemaVersion && !cfg.EnableSearch) {
		return nil, ErrIncompatible
	}
	if version < baseSchemaVersion {
		if _, err := provider.UpTo(ctx, baseSchemaVersion); err != nil {
			return nil, storageError(ctx, err)
		}
	}
	if err := bindContext(ctx, db, cfg); err != nil {
		return nil, err
	}
	if cfg.EnableSearch && version < searchSchemaVersion {
		if _, err := provider.UpTo(ctx, searchSchemaVersion); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(err, ErrLimit) {
				return nil, ErrLimit
			}
			if errors.Is(err, ErrCorrupt) {
				return nil, ErrCorrupt
			}
			return nil, storageError(ctx, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ok = true
	return &Archive{db: db, cfg: cfg}, nil
}

func prepareFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		f, e := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return ErrStorage
		}
		if f.Close() != nil {
			return ErrStorage
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return ErrStorage
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return ErrConfig
	}
	return nil
}

// Identify before migration, so an existing unrelated database is never
// intentionally initialized as an archive. Empty caller-selected DBs are OK.
func identify(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return storageError(ctx, err)
	}
	defer tx.Rollback()
	var id int
	if err = tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&id); err != nil {
		return storageError(ctx, err)
	}
	if id != applicationID {
		if id != 0 {
			return ErrIncompatible
		}
		var n int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'").Scan(&n); err != nil {
			return storageError(ctx, err)
		}
		if n != 0 {
			return ErrIncompatible
		}
		if _, err = tx.ExecContext(ctx, "PRAGMA application_id=1196376897"); err != nil {
			return storageError(ctx, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return storageError(ctx, err)
	}
	return nil
}

func bindContext(ctx context.Context, db *sql.DB, cfg Config) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return storageError(ctx, err)
	}
	defer tx.Rollback()
	var existing Config
	err = tx.QueryRowContext(ctx, "SELECT context_label,native_format FROM archive_meta WHERE id=1").Scan(&existing.Context, &existing.NativeFormat)
	if errors.Is(err, sql.ErrNoRows) {
		var n int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM conversations").Scan(&n); err != nil {
			return storageError(ctx, err)
		}
		if n != 0 {
			return ErrCorrupt
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO archive_meta(id,context_label,native_format) VALUES(1,?,?)", cfg.Context, cfg.NativeFormat); err != nil {
			return storageError(ctx, err)
		}
	} else if err != nil {
		return storageError(ctx, err)
	} else if existing.Context != cfg.Context || existing.NativeFormat != cfg.NativeFormat {
		return ErrIncompatible
	}
	if err = tx.Commit(); err != nil {
		return storageError(ctx, err)
	}
	return nil
}

func storageError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, sqlite3.BUSY) || errors.Is(err, sqlite3.LOCKED) {
		return ErrBusy
	}
	if errors.Is(err, sqlite3.CORRUPT) || errors.Is(err, sqlite3.NOTADB) {
		return ErrCorrupt
	}
	return ErrStorage
}

func (a *Archive) Close() error {
	if a == nil || a.db == nil {
		return nil
	}
	if err := a.db.Close(); err != nil {
		return ErrStorage
	}
	return nil
}

// Revision is an opaque record-version string, not an access token.
type Revision string

func validRevision(rev Revision) bool {
	if len(rev) != 32 || string(rev) != strings.ToLower(string(rev)) {
		return false
	}
	_, err := hex.DecodeString(string(rev))
	return err == nil
}
func newRevision() (Revision, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", ErrStorage
	}
	return Revision(hex.EncodeToString(b[:])), nil
}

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
