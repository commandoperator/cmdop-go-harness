// Package textedit implements the workspace's pure text and revision policy.
package textedit

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"
)

var (
	ErrTooLarge   = errors.New("textedit: text exceeds byte limit")
	ErrText       = errors.New("textedit: invalid UTF-8 text")
	ErrMatch      = errors.New("textedit: expected unique exact match")
	ErrLineEnding = errors.New("textedit: line-ending change")
)

// Validate checks the text and byte limit.
func Validate(s string, maxBytes int) error {
	if len(s) > maxBytes {
		return ErrTooLarge
	}
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return ErrText
	}
	return nil
}

// Digest returns the SHA-256 of the exact text bytes.
func Digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// ValidRevision checks the canonical lowercase hexadecimal representation.
func ValidRevision(s string) bool {
	if len(s) != 64 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// Edit computes one exact replacement. Inputs have already passed the
// caller's text checks; the resulting text and line endings are revalidated.
func Edit(old, oldText, newText string, maxBytes int) (string, error) {
	if oldText == "" {
		return "", ErrMatch
	}
	at := strings.Index(old, oldText)
	if at < 0 || strings.Contains(old[at+1:], oldText) {
		return "", ErrMatch
	}
	lineStart := strings.LastIndexByte(old[:at], '\n') + 1
	if at > lineStart && strings.Trim(old[lineStart:at], " \t") == "" {
		return "", ErrMatch
	}
	if len(old)-len(oldText)+len(newText) > maxBytes {
		return "", ErrTooLarge
	}
	next := old[:at] + newText + old[at+len(oldText):]
	if err := Validate(next, maxBytes); err != nil {
		return "", err
	}
	if !preserveLineEndings(old, next) {
		return "", ErrLineEnding
	}
	return next, nil
}

func preserveLineEndings(old, next string) bool {
	// Preserve homogeneous LF or CRLF files; mixed/CR-only input is
	// deliberately not edited in this first text-only implementation.
	without := strings.ReplaceAll(old, "\r\n", "")
	if strings.ContainsRune(old, '\r') {
		if strings.ContainsAny(without, "\r\n") {
			return false
		}
		return !strings.ContainsAny(strings.ReplaceAll(next, "\r\n", ""), "\r\n")
	}
	return !strings.ContainsRune(next, '\r')
}
