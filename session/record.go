package session

import (
	"bytes"
	"errors"

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/session/internal/recordcodec"
)

// The public session package owns the observable error categories. The codec
// is independent of the storage and public error definitions.
func encodeRecord(messages []agent.Message, v *agent.VerificationReport, format string) ([]byte, error) {
	b, err := recordcodec.Encode(messages, v, format)
	switch {
	case err == nil:
		return b, nil
	case errors.Is(err, recordcodec.ErrLimit):
		return nil, ErrLimit
	default:
		return nil, ErrIncomplete
	}
}

func decodeRecord(b []byte, format string) ([]agent.Message, *agent.VerificationReport, error) {
	messages, verification, err := recordcodec.Decode(b, format)
	if err != nil {
		return nil, nil, ErrCorrupt
	}
	return messages, verification, nil
}

func equalChecksum(a, b []byte) bool { return bytes.Equal(a, b) }
