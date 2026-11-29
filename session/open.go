package session

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/session/internal/sqlitefile"
	"github.com/ncruces/go-sqlite3"
	"github.com/pressly/goose/v3"
)

const (
	applicationID       = 0x474F4341
	baseSchemaVersion   = 1
	searchSchemaVersion = 2
)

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
	db, err := sqlitefile.Open(path, cfg.EnableSearch)
	if err != nil {
		switch {
		case errors.Is(err, sqlitefile.ErrPath):
			return nil, ErrConfig
		case errors.Is(err, sqlitefile.ErrFile):
			return nil, ErrStorage
		default:
			return nil, storageError(ctx, err)
		}
	}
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
