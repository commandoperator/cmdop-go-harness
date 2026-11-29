// Package recordcodec owns the private version-one persisted record format.
// It is independent of the database and does not execute stored history.
package recordcodec

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"

	agent "github.com/commandoperator/cmdop-go-harness"
)

const (
	MaxBytes    = 16 << 20
	MaxMessages = 2048
	MaxCalls    = 4096
)

var (
	ErrIncomplete = errors.New("recordcodec: incomplete record")
	ErrLimit      = errors.New("recordcodec: record limit exceeded")
	ErrCorrupt    = errors.New("recordcodec: corrupt record")
)

// Store native bytes separately from RawMessage to preserve their exact
// original representation through standard JSON encoding.
type messageRecord struct {
	Message    agent.Message `json:"message"`
	NativeData []byte        `json:"native_data,omitempty"`
}
type recordPayload struct {
	Version      int                       `json:"version"`
	Messages     []messageRecord           `json:"messages"`
	Verification *agent.VerificationReport `json:"verification,omitempty"`
}

func validateMessages(messages []agent.Message, v *agent.VerificationReport, format string) error {
	if len(messages) < 2 {
		return ErrIncomplete
	}
	if len(messages) > MaxMessages {
		return ErrLimit
	}
	last := messages[len(messages)-1]
	if last.Role != agent.RoleAssistant || len(last.ToolCalls) != 0 || (v != nil && !v.Passed()) {
		return ErrIncomplete
	}
	total, calls := 0, 0
	count := func(s string) bool {
		if len(s) > MaxBytes-total || !utf8.ValidString(s) {
			return false
		}
		total += len(s)
		return true
	}
	for _, m := range messages {
		if !count(string(m.Role)) || !count(m.Text) || len(m.ToolCallID) > 256 || !count(m.ToolCallID) {
			return ErrLimit
		}
		if len(m.ToolCalls) > MaxCalls-calls {
			return ErrLimit
		}
		calls += len(m.ToolCalls)
		for _, c := range m.ToolCalls {
			if len(c.ID) > 256 || len(c.Name) > 64 || !count(c.ID) || !count(c.Name) || !count(c.Arguments) {
				return ErrLimit
			}
		}
		if m.Native != nil {
			if len(m.Native.Data) > MaxBytes-total {
				return ErrLimit
			}
			total += len(m.Native.Data)
		}
	}
	if agent.ValidateHistory(messages, format) != nil {
		return ErrIncomplete
	}
	return nil
}

// Encode validates and serializes a completed conversation.
func Encode(messages []agent.Message, v *agent.VerificationReport, format string) ([]byte, error) {
	if err := validateMessages(messages, v, format); err != nil {
		return nil, err
	}
	p := recordPayload{Version: 1, Messages: make([]messageRecord, len(messages)), Verification: v}
	for i, m := range messages {
		if m.Native != nil {
			p.Messages[i].NativeData = m.Native.Data
			m.Native = nil
		}
		p.Messages[i].Message = m
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, ErrIncomplete
	}
	if len(b) > MaxBytes {
		return nil, ErrLimit
	}
	return b, nil
}

// Decode verifies the version-one representation and restores exact native bytes.
func Decode(b []byte, format string) ([]agent.Message, *agent.VerificationReport, error) {
	if len(b) == 0 || len(b) > MaxBytes || !utf8.Valid(b) {
		return nil, nil, ErrCorrupt
	}
	var p recordPayload
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil || p.Version != 1 || len(p.Messages) > MaxMessages {
		return nil, nil, ErrCorrupt
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return nil, nil, ErrCorrupt
	}
	messages := make([]agent.Message, len(p.Messages))
	for i, r := range p.Messages {
		m := r.Message
		if m.Native != nil {
			return nil, nil, ErrCorrupt
		}
		if r.NativeData != nil {
			m.Native = &agent.NativeHistory{Format: format, Data: json.RawMessage(r.NativeData)}
		}
		messages[i] = m
	}
	if validateMessages(messages, p.Verification, format) != nil {
		return nil, nil, ErrCorrupt
	}
	return messages, p.Verification, nil
}
