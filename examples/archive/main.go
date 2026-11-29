package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/session"
)

type model struct{}

func (model) Complete(_ context.Context, req agent.ModelRequest, _ func(string) error) (agent.ModelResponse, error) {
	return agent.ModelResponse{Text: fmt.Sprintf("Completed turn with %d messages", len(req.Messages))}, nil
}
func run() error {
	dir, err := os.MkdirTemp("", "agent-archive-example-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "history.db")
	ctx := context.Background()
	cfg := session.Config{Context: "example"}
	a, err := agent.New(agent.Config{Model: model{}})
	if err != nil {
		return err
	}
	store, err := session.Open(ctx, path, cfg)
	if err != nil {
		return err
	}
	result, runErr := a.Run(ctx, agent.Request{Prompt: "Hello"})
	revision, err := store.SaveCompleted(ctx, "demo", "", result, runErr)
	closeErr := store.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	store, err = session.Open(ctx, path, cfg)
	if err != nil {
		return err
	}
	defer store.Close()
	record, err := store.Load(ctx, "demo")
	if err != nil {
		return err
	}
	next, runErr := a.Run(ctx, agent.Request{Prompt: "Continue", History: record.Messages})
	_, err = store.SaveCompleted(ctx, "demo", revision, next, runErr)
	if err != nil {
		return err
	}
	fmt.Println(next.Text)
	return nil
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
