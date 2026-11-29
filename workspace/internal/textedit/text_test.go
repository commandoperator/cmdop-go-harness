package textedit

import (
	"errors"
	"strings"
	"testing"
)

func TestTextAndRevision(t *testing.T) {
	if err := Validate("é", 2); err != nil {
		t.Fatal(err)
	}
	if err := Validate("é", 1); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	for _, s := range []string{"a\x00b", string([]byte{0xff})} {
		if err := Validate(s, 10); !errors.Is(err, ErrText) {
			t.Fatal(err)
		}
	}
	const want = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got := Digest("abc"); got != want || !ValidRevision(got) {
		t.Fatal(got)
	}
	for _, r := range []string{"", want[:63], strings.ToUpper(want), strings.Repeat("g", 64)} {
		if ValidRevision(r) {
			t.Errorf("invalid revision accepted")
		}
	}
}
func TestEditPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, old, from, to, want string
		max                       int
		err                       error
	}{
		{"exact", "a = 1\n", "1", "2", "a = 2\n", 32, nil},
		{"whole indentation", "  a\n", "  a", "  b", "  b\n", 32, nil},
		{"CRLF", "a\r\nb\r\n", "a\r\n", "x\r\n", "x\r\nb\r\n", 32, nil},
		{"delete", "hello world", " world", "", "hello", 32, nil},
		{"empty", "abc", "", "x", "", 32, ErrMatch},
		{"missing", "abc", "z", "x", "", 32, ErrMatch},
		{"ambiguous", "aba", "a", "x", "", 32, ErrMatch},
		{"overlap", "aaa", "aa", "x", "", 32, ErrMatch},
		{"partial indent", "  a\n", "a", "b", "", 32, ErrMatch},
		{"oversize", "abc", "b", "long", "", 4, ErrTooLarge},
		{"mixed", "a\r\nb\n", "a", "x", "", 32, ErrLineEnding},
		{"new CR", "abc\n", "abc", "abc\r", "", 32, ErrLineEnding},
		{"change CRLF", "abc\r\n", "abc\r\n", "abc\n", "", 32, ErrLineEnding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Edit(tc.old, tc.from, tc.to, tc.max)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("got %q %v; want %q %v", got, err, tc.want, tc.err)
			}
		})
	}
}
