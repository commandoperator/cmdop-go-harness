// Package session provides an explicit local archive of completed library
// conversations. It does not run a model or resume an interrupted operation.
package session

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"

	"github.com/commandoperator/cmdop-go-harness/session/internal/recordcodec"
)

const (
	maxRecordBytes  = recordcodec.MaxBytes
	maxMessages     = recordcodec.MaxMessages
	maxHistoryCalls = recordcodec.MaxCalls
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
