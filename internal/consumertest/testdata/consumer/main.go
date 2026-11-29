package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/session"
	"github.com/commandoperator/cmdop-go-harness/workspace"
)

type fixtureModel struct{}

func (fixtureModel) Complete(_ context.Context, req agent.ModelRequest, emit func(string) error) (agent.ModelResponse, error) {
	for _, message := range req.Messages {
		if message.Role == agent.RoleTool {
			const answer = "Created hello.txt and verified its contents."
			if emit != nil {
				if err := emit(answer); err != nil {
					return agent.ModelResponse{}, err
				}
			}
			return agent.ModelResponse{Text: answer}, nil
		}
	}
	for _, tool := range req.Tools {
		if tool.Name == "create_file" {
			return agent.ModelResponse{ToolCalls: []agent.ToolCall{{
				ID: "create-1", Name: "create_file",
				Arguments: `{"path":"hello.txt","content":"hello from an external Go consumer\n"}`,
			}}}, nil
		}
	}
	return agent.ModelResponse{}, errors.New("consumer fixture: create_file tool missing")
}

func run() error {
	ctx := context.Background()
	root, err := os.MkdirTemp("", "cmdop-external-consumer-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)

	workspaceRoot := filepath.Join(root, "workspace")
	if err := os.Mkdir(workspaceRoot, 0700); err != nil {
		return err
	}
	ws, err := workspace.Open(workspaceRoot, workspace.Config{Writable: true})
	if err != nil {
		return err
	}
	defer ws.Close()

	tools, err := ws.Tools()
	if err != nil {
		return err
	}
	runtime, err := agent.New(agent.Config{Model: fixtureModel{}, Tools: tools})
	if err != nil {
		return err
	}
	result, err := runtime.Run(ctx, agent.Request{Prompt: "Create hello.txt with a greeting."})
	if err != nil {
		return err
	}
	if result.Text != "Created hello.txt and verified its contents." {
		return fmt.Errorf("unexpected final response: %q", result.Text)
	}

	snapshot, err := ws.Read(ctx, "hello.txt")
	if err != nil {
		return err
	}
	const expected = "hello from an external Go consumer\n"
	if snapshot.Content != expected {
		return fmt.Errorf("workspace content mismatch: %q", snapshot.Content)
	}

	store, err := session.Open(ctx, filepath.Join(root, "history.db"), session.Config{Context: "external-consumer"})
	if err != nil {
		return err
	}
	if _, err := store.SaveCompleted(ctx, "demo", "", result, nil); err != nil {
		_ = store.Close()
		return err
	}
	if err := store.Close(); err != nil {
		return err
	}

	store, err = session.Open(ctx, filepath.Join(root, "history.db"), session.Config{Context: "external-consumer"})
	if err != nil {
		return err
	}
	defer store.Close()
	record, err := store.Load(ctx, "demo")
	if err != nil {
		return err
	}
	if len(record.Messages) != len(result.Messages) ||
		record.Messages[len(record.Messages)-1].Text != result.Text {
		return errors.New("archived result does not match completed run")
	}
	if len(record.Messages) < 3 || record.Messages[len(record.Messages)-2].Role != agent.RoleTool {
		return errors.New("tool execution history was not persisted")
	}
	if err := runProviderAdapters(); err != nil {
		return err
	}
	if err := runExternalProviderToolCycles(); err != nil {
		return err
	}

	fmt.Println("external consumer contract: PASS")
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
