package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	agent "github.com/commandoperator/cmdop-go-harness"
	sqlitedriver "github.com/ncruces/go-sqlite3/driver"
)

func fixtureResult(text string) agent.Result {
	return agent.Result{Text: text, Steps: 1, Messages: []agent.Message{{Role: agent.RoleUser, Text: "fixture"}, {Role: agent.RoleAssistant, Text: text}}}
}
func config() Config { return Config{Context: "fixture-context"} }
func openArchive(t *testing.T, path string, cfg Config) *Archive {
	t.Helper()
	a, err := Open(context.Background(), path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}
func save(t *testing.T, a *Archive, id string, expected Revision, r agent.Result) Revision {
	t.Helper()
	v, err := a.SaveCompleted(context.Background(), id, expected, r, nil)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func load(t *testing.T, a *Archive, id string) Record {
	t.Helper()
	r, err := a.Load(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestArchiveRoundTripExactNativeAndVerification(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "archive ?#.db")
	cfg := config()
	cfg.NativeFormat = "fixture.native"
	a := openArchive(t, path, cfg)
	code := 0
	native := json.RawMessage("{ \"n\":9007199254740993, \"opaque\":\"AQIDBA==\" }\n")
	args := "{ \"n\":9007199254740993 }"
	r := agent.Result{Text: "done", Steps: 2, ToolCalls: 1, Messages: []agent.Message{
		{Role: agent.RoleSystem, Text: "system"},
		{Role: agent.RoleUser, Text: "fixture"},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "call", Name: "add", Arguments: args}}, Native: &agent.NativeHistory{Format: cfg.NativeFormat, Data: native}},
		{Role: agent.RoleTool, ToolCallID: "call", Text: "9007199254740993"},
		{Role: agent.RoleAssistant, Text: "done"},
	}, Verification: &agent.VerificationReport{Checks: []agent.CheckResult{{Name: "test", Status: agent.CheckPassed, ExitCode: &code}}}}
	rev := save(t, a, "one", "", r)
	rec := load(t, a, "one")
	if rec.Revision != rev || rec.ID != "one" || !reflect.DeepEqual(rec.Messages, r.Messages) || !reflect.DeepEqual(rec.Verification, r.Verification) {
		t.Fatal("record round-trip changed")
	}
	rec.Messages[2].Native.Data[0] = '!'
	rec.Messages[2].ToolCalls[0].Arguments = "changed"
	*rec.Verification.Checks[0].ExitCode = 7
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a = openArchive(t, path, cfg)
	rec = load(t, a, "one")
	if !bytes.Equal(rec.Messages[2].Native.Data, native) || rec.Messages[2].ToolCalls[0].Arguments != args || !rec.Verification.Passed() {
		t.Fatal("persistent bytes or report changed")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("database permissions", err)
		}
	}
	for _, other := range []Config{{Context: "other", NativeFormat: cfg.NativeFormat}, {Context: cfg.Context}} {
		foreign, err := Open(ctx, path, other)
		if foreign != nil {
			foreign.Close()
		}
		if !errors.Is(err, ErrIncompatible) {
			t.Fatalf("wrong context accepted: %v", err)
		}
	}
}

func TestArchiveRejectsIncompleteAndInvalidResult(t *testing.T) {
	a := openArchive(t, filepath.Join(t.TempDir(), "archive.db"), config())
	ctx := context.Background()
	valid := fixtureResult("done")
	for _, tc := range []struct {
		name   string
		change func(*agent.Result)
		runErr error
		want   error
	}{
		{"failed_run", func(*agent.Result) {}, errors.New("private detail"), ErrIncomplete},
		{"wrong_text", func(r *agent.Result) { r.Text = "other" }, nil, ErrIncomplete},
		{"no_steps", func(r *agent.Result) { r.Steps = 0 }, nil, ErrIncomplete},
		{"no_answer", func(r *agent.Result) { r.Messages = r.Messages[:1] }, nil, ErrIncomplete},
		{"failed_verification", func(r *agent.Result) {
			r.Verification = &agent.VerificationReport{Checks: []agent.CheckResult{{Name: "test", Status: agent.CheckFailed}}}
		}, nil, ErrIncomplete},
		{"unpaired_tool", func(r *agent.Result) {
			r.Messages[1].ToolCalls = []agent.ToolCall{{ID: "call", Name: "add", Arguments: "{}"}}
		}, nil, ErrIncomplete},
		{"native_disabled", func(r *agent.Result) {
			r.Messages[1].Native = &agent.NativeHistory{Format: "fixture", Data: json.RawMessage("{}")}
		}, nil, ErrIncomplete},
		{"invalid_utf8", func(r *agent.Result) { r.Messages[0].Text = string([]byte{0xff}) }, nil, ErrLimit},
		{"oversize", func(r *agent.Result) { r.Messages[0].Text = strings.Repeat("x", maxRecordBytes+1) }, nil, ErrLimit},
		{"too_many", func(r *agent.Result) {
			r.Messages = make([]agent.Message, maxMessages+1)
			r.Messages[len(r.Messages)-1] = agent.Message{Role: agent.RoleAssistant, Text: r.Text}
		}, nil, ErrLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := fixtureResult("done")
			tc.change(&r)
			rev, err := a.SaveCompleted(ctx, "bad", "", r, tc.runErr)
			if !errors.Is(err, tc.want) || rev != "" {
				t.Fatalf("rev=%q err=%v", rev, err)
			}
			if _, err = a.Load(ctx, "bad"); !errors.Is(err, ErrNotFound) {
				t.Fatal(err)
			}
		})
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := a.SaveCompleted(cancelled, "x", "", valid, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := a.Load(cancelled, "x"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := a.List(cancelled, "", 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestArchiveRevisionsConcurrentHandlesAndList(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "archive.db")
	a := openArchive(t, path, config())
	b := openArchive(t, path, config())
	r := fixtureResult("one")
	old := save(t, a, "a", "", r)
	if _, err := b.SaveCompleted(ctx, "a", "", r, nil); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	outcomes := make(chan error, 8)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := a
			if i%2 != 0 {
				s = b
			}
			_, err := s.SaveCompleted(ctx, "a", old, fixtureResult("updated"), nil)
			outcomes <- err
		}()
	}
	wg.Wait()
	close(outcomes)
	wins, conflicts := 0, 0
	for err := range outcomes {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if wins != 1 || conflicts != 7 {
		t.Fatalf("wins=%d conflicts=%d", wins, conflicts)
	}
	current := load(t, b, "a").Revision
	if current == old {
		t.Fatal("revision unchanged")
	}
	if err := a.Delete(ctx, "a", old); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if err := a.Delete(ctx, "a", current); err != nil {
		t.Fatal(err)
	}
	recreated := save(t, b, "a", "", r)
	if recreated == old || recreated == current {
		t.Fatal("revision reused")
	}
	if _, err := a.SaveCompleted(ctx, "a", old, r, nil); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	for _, id := range []string{"c", "b", "d"} {
		save(t, a, id, "", r)
	}
	page, err := a.List(ctx, "", 2)
	if err != nil || len(page.Entries) != 2 || page.Entries[0].ID != "a" || page.Entries[1].ID != "b" || page.Next != "b" {
		t.Fatalf("%+v %v", page, err)
	}
	page, err = a.List(ctx, page.Next, 2)
	if err != nil || len(page.Entries) != 2 || page.Entries[0].ID != "c" || page.Entries[1].ID != "d" || page.Next != "" {
		t.Fatalf("%+v %v", page, err)
	}
	if _, err = a.List(ctx, "", 201); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
}

func TestArchiveCorruptionAndIncompatibleDatabase(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "archive.db")
	a := openArchive(t, path, config())
	save(t, a, "one", "", fixtureResult("one"))
	// A changed payload with unchanged checksum must be rejected.
	if _, err := a.db.ExecContext(ctx, "UPDATE conversations SET payload=? WHERE id='one'", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Load(ctx, "one"); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	// Also reject an unsupported record version even with matching checksum.
	payload := []byte("{\"version\":999,\"messages\":[]}")
	sum := sha256.Sum256(payload)
	if _, err := a.db.ExecContext(ctx, "UPDATE conversations SET payload=?,checksum=? WHERE id='one'", payload, sum[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Load(ctx, "one"); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	foreign := filepath.Join(dir, "foreign.db")
	f, err := os.OpenFile(foreign, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	db, err := sqlitedriver.Open(foreign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE sqliteX_fixture (n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	other, err := Open(ctx, foreign, config())
	if other != nil {
		other.Close()
	}
	if !errors.Is(err, ErrIncompatible) {
		t.Fatalf("foreign DB accepted: %v", err)
	}
	db, err = sqlitedriver.Open(foreign)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='archive_schema_version'").Scan(&n); err != nil || n != 0 {
		t.Fatal("foreign schema changed", err)
	}
	if _, err = Open(ctx, "relative.db", config()); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
	if _, err = Open(ctx, dir, config()); !errors.Is(err, ErrConfig) {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		bad := filepath.Join(dir, "public.db")
		if err = os.WriteFile(bad, nil, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err = Open(ctx, bad, config()); !errors.Is(err, ErrConfig) {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "link.db")
	if os.Symlink(path, link) == nil {
		if _, err = Open(ctx, link, config()); !errors.Is(err, ErrConfig) {
			t.Fatal(err)
		}
	}
}

// The child intentionally exits without closing its SQLite connection.
// This tests process interruption, not a physical power-loss guarantee.
func TestArchiveCrashHelper(t *testing.T) {
	mode := os.Getenv("ARCHIVE_FIXTURE_MODE")
	if mode == "" {
		return
	}
	ctx := context.Background()
	cfg := config()
	cfg.EnableSearch = os.Getenv("ARCHIVE_FIXTURE_SEARCH") == "1"
	a, err := Open(ctx, os.Getenv("ARCHIVE_FIXTURE_PATH"), cfg)
	if err != nil {
		os.Exit(91)
	}
	old, err := a.Load(ctx, "one")
	if err != nil {
		os.Exit(92)
	}
	if mode == "commit" {
		if _, err = a.SaveCompleted(ctx, "one", old.Revision, fixtureResult("committed"), nil); err != nil {
			os.Exit(93)
		}
		os.Exit(17)
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		os.Exit(94)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE conversations SET payload=? WHERE id='one'", []byte("interrupted")); err != nil {
		os.Exit(95)
	}
	if cfg.EnableSearch {
		if err = replaceSearch(ctx, tx, "one", fixtureResult("uncommittedneedle").Messages); err != nil {
			os.Exit(96)
		}
	}
	os.Exit(17)
}
func TestArchiveProcessExitRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.db")
	a := openArchive(t, path, config())
	old := save(t, a, "one", "", fixtureResult("original"))
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"rollback", "commit"} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestArchiveCrashHelper$")
		cmd.Env = append(os.Environ(), "ARCHIVE_FIXTURE_PATH="+path, "ARCHIVE_FIXTURE_MODE="+mode, "GORACE=atexit_sleep_ms=0")
		err = cmd.Run()
		cancel()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 17 {
			t.Fatalf("child %s: %v", mode, err)
		}
		b := openArchive(t, path, config())
		r := load(t, b, "one")
		text := r.Messages[len(r.Messages)-1].Text
		if mode == "rollback" && (text != "original" || r.Revision != old) {
			t.Fatal("uncommitted data persisted")
		}
		if mode == "commit" && (text != "committed" || r.Revision == old) {
			t.Fatal("committed data lost")
		}
		if err = b.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIndexedArchiveProcessExitRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.db")
	a := openArchive(t, path, searchConfig())
	old := save(t, a, "one", "", fixtureResult("originalneedle"))
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"rollback", "commit"} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestArchiveCrashHelper$")
		cmd.Env = append(os.Environ(), "ARCHIVE_FIXTURE_PATH="+path, "ARCHIVE_FIXTURE_MODE="+mode, "ARCHIVE_FIXTURE_SEARCH=1", "GORACE=atexit_sleep_ms=0")
		err = cmd.Run()
		cancel()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 17 {
			t.Fatalf("child %s: %v", mode, err)
		}
		b := openArchive(t, path, searchConfig())
		r := load(t, b, "one")
		if q := search(t, b, "uncommittedneedle", 10); len(q.Hits) != 0 {
			t.Fatal("uncommitted index visible", q)
		}
		if mode == "rollback" {
			if r.Revision != old || len(search(t, b, "originalneedle", 10).Hits) != 1 {
				t.Fatal("rollback lost original data/index")
			}
		} else {
			if r.Revision == old || len(search(t, b, "committed", 10).Hits) != 1 || len(search(t, b, "originalneedle", 10).Hits) != 0 {
				t.Fatal("commit lost new data/index")
			}
		}
		if err = b.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
