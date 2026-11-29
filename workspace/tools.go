package workspace

import (
	"context"
	"encoding/json"
	"errors"

	agent "github.com/commandoperator/cmdop-go-agent"
)

// Tools returns read-only tools unless write access was explicitly granted
// when the workspace was opened. The caller still chooses which to register.
func (w *Workspace) Tools() ([]agent.Tool, error) {
	read, err := agent.NewTool(agent.ToolSpec{
		Name: "read_file", Description: "Read a complete UTF-8 text file by workspace-relative path; returns a content revision. Re-read before changing stale files.",
		InputSchema: json.RawMessage("{\"type\":\"object\",\"properties\":{\"path\":{\"type\":\"string\"}},\"required\":[\"path\"],\"additionalProperties\":false}"),
	}, func(ctx context.Context, in struct {
		Path string `json:"path"`
	}) (Snapshot, error) {
		s, e := w.Read(ctx, in.Path)
		if e != nil {
			return Snapshot{}, safeFailure(e)
		}
		b, e := json.Marshal(s)
		if e != nil || len(b) > 60<<10 {
			return Snapshot{}, safeFailure(ErrTooLarge)
		}
		return s, nil
	})
	if err != nil {
		return nil, err
	}
	out := []agent.Tool{read}
	if !w.writable {
		return out, nil
	}
	create, err := agent.NewTool(agent.ToolSpec{
		Name: "create_file", Description: "Create a new UTF-8 file in an existing workspace directory. Never overwrites an existing entry.",
		InputSchema: json.RawMessage("{\"type\":\"object\",\"properties\":{\"path\":{\"type\":\"string\"},\"content\":{\"type\":\"string\"}},\"required\":[\"path\",\"content\"],\"additionalProperties\":false}"),
	}, func(ctx context.Context, in struct {
		Path    string  `json:"path"`
		Content *string `json:"content"`
	}) (Mutation, error) {
		if in.Content == nil {
			return Mutation{}, safeFailure(ErrText)
		}
		m, e := w.Create(ctx, in.Path, *in.Content)
		return m, safeFailure(e)
	})
	if err != nil {
		return nil, err
	}
	replace, err := agent.NewTool(agent.ToolSpec{
		Name: "replace_file", Description: "Replace a complete UTF-8 file using the exact revision returned by read_file. Stale revisions are rejected.",
		InputSchema: json.RawMessage("{\"type\":\"object\",\"properties\":{\"path\":{\"type\":\"string\"},\"revision\":{\"type\":\"string\"},\"content\":{\"type\":\"string\"}},\"required\":[\"path\",\"revision\",\"content\"],\"additionalProperties\":false}"),
	}, func(ctx context.Context, in struct {
		Path     string  `json:"path"`
		Revision string  `json:"revision"`
		Content  *string `json:"content"`
	}) (Mutation, error) {
		if in.Content == nil {
			return Mutation{}, safeFailure(ErrText)
		}
		m, e := w.Replace(ctx, in.Path, in.Revision, *in.Content)
		return m, safeFailure(e)
	})
	if err != nil {
		return nil, err
	}
	edit, err := agent.NewTool(agent.ToolSpec{
		Name: "edit_file", Description: "Replace one exact, uniquely matched text fragment. Supply the current revision and exact indentation and line endings.",
		InputSchema: json.RawMessage("{\"type\":\"object\",\"properties\":{\"path\":{\"type\":\"string\"},\"revision\":{\"type\":\"string\"},\"old_text\":{\"type\":\"string\"},\"new_text\":{\"type\":\"string\"}},\"required\":[\"path\",\"revision\",\"old_text\",\"new_text\"],\"additionalProperties\":false}"),
	}, func(ctx context.Context, in struct {
		Path     string  `json:"path"`
		Revision string  `json:"revision"`
		Old      *string `json:"old_text"`
		New      *string `json:"new_text"`
	}) (Mutation, error) {
		if in.Old == nil || in.New == nil {
			return Mutation{}, safeFailure(ErrText)
		}
		m, e := w.Edit(ctx, in.Path, in.Revision, *in.Old, *in.New)
		return m, safeFailure(e)
	})
	if err != nil {
		return nil, err
	}
	return append(out, create, replace, edit), nil
}

func safeFailure(err error) error {
	if err == nil {
		return nil
	}
	for _, safe := range []error{ErrPath, ErrReadOnly, ErrNotRegular, ErrTooLarge, ErrText, ErrRevision, ErrExists, ErrMissing, ErrIO, ErrClosed, ErrMatch, ErrLineEnding, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, safe) {
			return &agent.ToolFailure{Message: safe.Error()}
		}
	}
	return err
}
