// Package sqlitefile owns the archive's private SQLite file and connection
// policy. Schema and transaction ownership stay in package session.
package sqlitefile

import (
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	sqlitedriver "github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/fts5"
)

var (
	ErrPath = errors.New("sqlitefile: invalid file path or permissions")
	ErrFile = errors.New("sqlitefile: file operation failed")
)

// Open validates the observed file and creates a single-connection handle.
// The caller owns context checks, archive identity, migrations and Close.
func Open(path string, enableSearch bool) (*sql.DB, error) {
	path = filepath.Clean(path)
	p := filepath.ToSlash(path)
	if strings.HasPrefix(p, "//") {
		return nil, ErrPath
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
	if enableSearch {
		db, err = sqlitedriver.Open(u.String(), fts5.Register)
	} else {
		db, err = sqlitedriver.Open(u.String())
	}
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func prepareFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		f, e := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return ErrFile
		}
		if f.Close() != nil {
			return ErrFile
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return ErrFile
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return ErrPath
	}
	return nil
}
