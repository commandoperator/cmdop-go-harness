package session

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	agent "github.com/commandoperator/cmdop-go-harness"
)

func searchConfig() Config {
	c := config()
	c.EnableSearch = true
	return c
}

func searchableResult() agent.Result {
	return agent.Result{Text: "Привет мир. café alpha beta", Steps: 2, ToolCalls: 1, Messages: []agent.Message{
		{Role: agent.RoleSystem, Text: "systemsecret"},
		{Role: agent.RoleUser, Text: "中文检索测试"},
		{Role: agent.RoleAssistant, Text: "visible phrase", ToolCalls: []agent.ToolCall{{ID: "call-one", Name: "read", Arguments: "{\"secret\":\"argumentsecret\"}"}}},
		{Role: agent.RoleTool, ToolCallID: "call-one", Text: "resultsecret"},
		{Role: agent.RoleAssistant, Text: "Привет мир. café alpha beta"},
	}}
}
func search(t *testing.T, a *Archive, query string, limit int) SearchResult {
	t.Helper()
	r, err := a.Search(context.Background(), query, limit)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestArchiveSearchOptInMigrationAndScope(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "archive.db")
	old := openArchive(t, path, config())
	rev := save(t, old, "a", "", searchableResult())
	if _, err := old.Search(ctx, "Привет", 10); !errors.Is(err, ErrSearchDisabled) {
		t.Fatal(err)
	}
	var count int
	if err := old.db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='archive_search'").Scan(&count); err != nil || count != 0 {
		t.Fatal("index created before opt-in", err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	wrong := searchConfig()
	wrong.Context = "different"
	a, err := Open(ctx, path, wrong)
	if a != nil {
		a.Close()
	}
	if !errors.Is(err, ErrIncompatible) {
		t.Fatal("wrong context opened", err)
	}
	// Context mismatch must not enable search on the existing archive.
	old = openArchive(t, path, config())
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	a = openArchive(t, path, searchConfig())
	hits := search(t, a, "ПРИВЕТ", 10)
	if len(hits.Hits) != 1 || hits.More || hits.Hits[0].ID != "a" || hits.Hits[0].Revision != rev || hits.Hits[0].MessageIndex != 4 || !strings.Contains(hits.Hits[0].Snippet, "Привет") {
		t.Fatalf("%+v", hits)
	}
	for _, q := range []string{"cafe", "alpha beta", "中文检索测试", "visible phrase"} {
		if r := search(t, a, q, 10); len(r.Hits) != 1 {
			t.Fatalf("query %q: %+v", q, r)
		}
	}
	for _, q := range []string{"systemsecret", "argumentsecret", "resultsecret", "alpha OR beta", "beta visible", "中文", "\""} {
		if r := search(t, a, q, 10); len(r.Hits) != 0 {
			t.Fatalf("query %q returned %+v", q, r)
		}
	}
	if got := load(t, a, "a"); got.Revision != rev || got.Messages[0].Text != "systemsecret" {
		t.Fatal("original record changed")
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	a = openArchive(t, path, searchConfig())
	if r := search(t, a, "Привет", 1); len(r.Hits) != 1 {
		t.Fatal(r)
	}
	disabled, err := Open(ctx, path, config())
	if disabled != nil {
		disabled.Close()
	}
	if !errors.Is(err, ErrIncompatible) {
		t.Fatal("downgrade accepted", err)
	}
}

func TestArchiveSearchNativeExcludedAndBounded(t *testing.T) {
	cfg := searchConfig()
	cfg.NativeFormat = "fixture.native"
	a := openArchive(t, filepath.Join(t.TempDir(), "archive.db"), cfg)
	r := fixtureResult(strings.Repeat("界", 1024) + " needle " + strings.Repeat("界", 1024))
	r.Messages[1].Native = &agent.NativeHistory{Format: cfg.NativeFormat, Data: json.RawMessage("{\"data\":\"opaquesecret\"}")}
	save(t, a, "a", "", r)
	save(t, a, "b", "", fixtureResult("needle"))
	if out := search(t, a, "opaquesecret", 10); len(out.Hits) != 0 {
		t.Fatal(out)
	}
	out := search(t, a, "needle", 1)
	if !out.More || len(out.Hits) != 1 || len(out.Hits[0].Snippet) > maxSnippetBytes {
		t.Fatal(out)
	}
	out = search(t, a, "needle", 10)
	if out.More || len(out.Hits) != 2 {
		t.Fatal(out)
	}
	for _, q := range []string{"", " ", "a\nb", strings.Repeat("x", 257), string([]byte{0xff})} {
		if _, err := a.Search(context.Background(), q, 1); !errors.Is(err, ErrConfig) {
			t.Fatal(err)
		}
	}
	if _, err := a.Search(context.Background(), "needle", 101); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Search(ctx, "needle", 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestArchiveSearchAtomicUpdatesAndDeletes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "archive.db")
	a := openArchive(t, path, searchConfig())
	b := openArchive(t, path, searchConfig())
	old := save(t, a, "a", "", fixtureResult("originalneedle"))
	// Force index insertion to fail after the source update.
	if _, err := a.db.Exec("CREATE TRIGGER fail_index BEFORE INSERT ON archive_search_documents BEGIN SELECT RAISE(ABORT,'fixture failure'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SaveCompleted(ctx, "a", old, fixtureResult("newneedle"), nil); err == nil {
		t.Fatal("index failure committed")
	}
	if got := load(t, a, "a"); got.Revision != old || got.Messages[1].Text != "originalneedle" {
		t.Fatal("source update not rolled back")
	}
	if r := search(t, a, "originalneedle", 10); len(r.Hits) != 1 {
		t.Fatal("old index lost", r)
	}
	if r := search(t, a, "newneedle", 10); len(r.Hits) != 0 {
		t.Fatal(r)
	}
	if _, err := a.db.Exec("DROP TRIGGER fail_index"); err != nil {
		t.Fatal(err)
	}
	current := save(t, b, "a", old, fixtureResult("newneedle"))
	if _, err := a.SaveCompleted(ctx, "a", old, fixtureResult("stale"), nil); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if r := search(t, a, "originalneedle", 10); len(r.Hits) != 0 {
		t.Fatal("stale index", r)
	}
	if r := search(t, a, "newneedle", 10); len(r.Hits) != 1 || r.Hits[0].Revision != current {
		t.Fatal(r)
	}
	if err := a.Delete(ctx, "a", old); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err := a.db.Exec("CREATE TRIGGER fail_delete BEFORE DELETE ON archive_search_documents BEGIN SELECT RAISE(ABORT,'fixture failure'); END"); err != nil {
		t.Fatal(err)
	}
	if err := b.Delete(ctx, "a", current); err == nil {
		t.Fatal("delete committed despite index failure")
	}
	if got := load(t, a, "a"); got.Revision != current {
		t.Fatal("source deletion not rolled back")
	}
	if r := search(t, a, "newneedle", 10); len(r.Hits) != 1 {
		t.Fatal(r)
	}
	if _, err := a.db.Exec("DROP TRIGGER fail_delete"); err != nil {
		t.Fatal(err)
	}
	if err := b.Delete(ctx, "a", current); err != nil {
		t.Fatal(err)
	}
	if r := search(t, a, "newneedle", 10); len(r.Hits) != 0 {
		t.Fatal(r)
	}
	save(t, b, "a", "", fixtureResult("recreated"))
	if r := search(t, a, "recreated", 10); len(r.Hits) != 1 {
		t.Fatal(r)
	}
}

func TestArchiveSearchMigrationRollback(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "archive.db")
	a := openArchive(t, path, config())
	save(t, a, "a", "", fixtureResult("validneedle"))
	save(t, a, "b", "", fixtureResult("bad"))
	if _, err := a.db.Exec("UPDATE conversations SET payload=? WHERE id='b'", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := Open(ctx, path, searchConfig())
	if b != nil {
		b.Close()
	}
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("migration must reject corruption: %v", err)
	}
	a = openArchive(t, path, config())
	var n int
	if err = a.db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name IN ('archive_search','archive_search_documents')").Scan(&n); err != nil || n != 0 {
		t.Fatal("partial migration committed", n, err)
	}
	if r := load(t, a, "a"); r.Messages[1].Text != "validneedle" {
		t.Fatal(r)
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveSearchTransactionRollback(t *testing.T) {
	ctx := context.Background()
	a := openArchive(t, filepath.Join(t.TempDir(), "archive.db"), searchConfig())
	rev := save(t, a, "a", "", fixtureResult("originalneedle"))
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = replaceSearch(ctx, tx, "a", fixtureResult("uncommittedneedle").Messages); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE conversations SET payload=? WHERE id='a'", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := load(t, a, "a"); got.Revision != rev {
		t.Fatal(got)
	}
	if r := search(t, a, "uncommittedneedle", 10); len(r.Hits) != 0 {
		t.Fatal(r)
	}
	if r := search(t, a, "originalneedle", 10); len(r.Hits) != 1 {
		t.Fatal(r)
	}
}

func TestArchiveSearchOldHandleCannotWriteAfterUpgrade(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "archive.db")
	old := openArchive(t, path, config())
	rev := save(t, old, "a", "", fixtureResult("oldneedle"))
	// Deliberately violate the documented close-before-migrate requirement
	// to verify this version's defense. Earlier binaries must be closed.
	a := openArchive(t, path, searchConfig())
	if _, err := old.SaveCompleted(ctx, "a", rev, fixtureResult("badneedle"), nil); !errors.Is(err, ErrIncompatible) {
		t.Fatal(err)
	}
	if err := old.Delete(ctx, "a", rev); !errors.Is(err, ErrIncompatible) {
		t.Fatal(err)
	}
	if r := search(t, a, "oldneedle", 10); len(r.Hits) != 1 {
		t.Fatal(r)
	}
	var n int
	if err := a.db.QueryRow("PRAGMA trusted_schema").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("trusted_schema enabled")
	}
}

func TestArchiveSearchBackfillLimit(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "archive.db")
	a := openArchive(t, path, config())
	save(t, a, "seed", "", fixtureResult("needle"))
	// Synthetic valid rows exceed the initial migration bound.
	_, err := a.db.Exec(`WITH RECURSIVE seq(i) AS (
		SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<1024
	) INSERT INTO conversations(id,revision,payload,checksum)
	SELECT printf('r%04d',i),revision,payload,checksum FROM seq,conversations WHERE id='seed'`)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := Open(ctx, path, searchConfig())
	if b != nil {
		b.Close()
	}
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("oversized migration returned %v", err)
	}
	a = openArchive(t, path, config())
	var n int
	if err = a.db.QueryRow("SELECT count(*) FROM conversations").Scan(&n); err != nil || n != 1025 {
		t.Fatal(n, err)
	}
	if err = a.db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='archive_search'").Scan(&n); err != nil || n != 0 {
		t.Fatal("partial index", n, err)
	}
}
