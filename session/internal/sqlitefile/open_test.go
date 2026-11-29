package sqlitefile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestOpenFileAndConnectionPolicy(t *testing.T) {
	p := filepath.Join(t.TempDir(), "archive ?#.db")
	db, err := Open(p, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatal("missing file", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("unexpected file permissions", info.Mode())
	}
	if db.Stats().MaxOpenConnections != 1 {
		t.Fatal("connection bound changed")
	}
	ctx := context.Background()
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"PRAGMA busy_timeout", 500},
		{"PRAGMA synchronous", 2},
		{"PRAGMA trusted_schema", 0},
	} {
		var got int
		if err = db.QueryRowContext(ctx, tc.query).Scan(&got); err != nil || got != tc.want {
			t.Fatalf("%s: %d, %v", tc.query, got, err)
		}
	}
	if _, err = db.ExecContext(ctx, "CREATE VIRTUAL TABLE fixture USING fts5(body)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO fixture(body) VALUES ('fixture needle')"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM fixture WHERE fixture MATCH 'needle'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
func TestOpenRejectsObservedNonregularAndMissingParent(t *testing.T) {
	dir := t.TempDir()
	if _, err := Open(dir, false); !errors.Is(err, ErrPath) {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(dir, "missing", "file.db"), false); !errors.Is(err, ErrFile) {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		file := filepath.Join(dir, "public.db")
		if err := os.WriteFile(file, nil, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(file, false); !errors.Is(err, ErrPath) {
			t.Fatal(err)
		}
	}
}
