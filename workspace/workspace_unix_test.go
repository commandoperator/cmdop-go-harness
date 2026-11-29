//go:build linux || darwin

package workspace

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSpecialFileIsRejectedBeforeOpen(t *testing.T) {
	dir, w := open(t, Config{Writable: true})
	must(t, syscall.Mkfifo(filepath.Join(dir, "pipe"), 0600))
	_, err := w.Read(context.Background(), "pipe")
	is(t, err, ErrNotRegular)
	_, err = w.Replace(context.Background(), "pipe", "", "text")
	is(t, err, ErrNotRegular)
}

func TestReplacePreservesModeAndDoesNotWriteThroughHardLink(t *testing.T) {
	dir, w := open(t, Config{Writable: true})
	ctx := context.Background()
	outside := filepath.Join(t.TempDir(), "outside")
	must(t, os.WriteFile(outside, []byte("original"), 0640))
	must(t, os.Chmod(outside, 0640))
	must(t, os.Link(outside, filepath.Join(dir, "alias")))
	s := snapshot(t, w, "alias")
	_, err := w.Replace(ctx, s.Path, s.Revision, "replacement")
	must(t, err)
	b, err := os.ReadFile(outside)
	must(t, err)
	if string(b) != "original" || snapshot(t, w, "alias").Content != "replacement" {
		t.Fatal("replacement wrote through hard link")
	}
	info, err := os.Stat(filepath.Join(dir, "alias"))
	must(t, err)
	if info.Mode().Perm() != 0640 {
		t.Fatalf("mode=%o", info.Mode().Perm())
	}
}
