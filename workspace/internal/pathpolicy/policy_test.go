package pathpolicy

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalName(t *testing.T) {
	for _, name := range []string{"README.md", "src/main.go", "a/.gitignore", "unicode/файл.txt", "a/b c.txt"} {
		got, err := LocalName(name)
		if err != nil || got != filepath.FromSlash(name) {
			t.Errorf("%q: %q %v", name, got, err)
		}
	}
	for _, name := range []string{"", ".", "..", "../escape", "/absolute", "a//b", "a/./b", "a/../b", "a\\b", "C:relative", "a/.git/config", "a/.SSH/id", "a/.AWS/config", ".ENV.production", "a/" + TempPrefix + "file", "a/trailing.", "a/trailing ", "a/\x00", "a/\n", strings.Repeat("a/", 64) + "b", strings.Repeat("x", 256), string([]byte{0xff})} {
		if got, err := LocalName(name); got != "" || !errors.Is(err, ErrPath) {
			t.Errorf("accepted invalid name %q: %q %v", name, got, err)
		}
	}
}
func TestRestrictedGlob(t *testing.T) {
	for _, g := range []string{"**", "*.go", "src/**/test?.go", "[ab]*.txt", "a*b*c"} {
		if !ValidGlob(g) {
			t.Errorf("rejected %q", g)
		}
	}
	for _, g := range []string{"", ".", "../*", "/tmp/*", "a//b", "**/**", "a**", "a*b*c*d", "{a,b}", "a\\*", "[", "a:b", "a\nb", strings.Repeat("a", 257), "a*/b*/c*/d*/e*/f*/g*/h*/i*"} {
		if ValidGlob(g) {
			t.Errorf("accepted %q", g)
		}
	}
}
