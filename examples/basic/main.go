// The basic example runs a model/tool conversation without external services.
package main

import (
	"context"
	"fmt"
	"log"

	agent "github.com/commandoperator/cmdop-go-harness"
)

type input struct {
	A int `json:"a"`
	B int `json:"b"`
}

// demoModel is a scripted model used to demonstrate the interface offline.
type demoModel struct{}

func (demoModel) Complete(_ context.Context, req agent.ModelRequest, emit func(string) error) (agent.ModelResponse, error) {
	last := req.Messages[len(req.Messages)-1]
	if last.Role == agent.RoleUser {
		return agent.ModelResponse{ToolCalls: []agent.ToolCall{{ID: "sum-1", Name: "add", Arguments: `{"a":2,"b":3}`}}}, nil
	}
	text := "Tool result: " + last.Text
	if err := emit(text); err != nil {
		return agent.ModelResponse{}, err
	}
	return agent.ModelResponse{Text: text}, nil
}

func main() {
	tool, err := agent.NewTool(agent.ToolSpec{
		Name: "add", Description: "Add two integers",
		InputSchema: []byte(`{"type":"object","properties":{"a":{"type":"integer"},"b":{"type":"integer"}},"required":["a","b"]}`),
	}, func(_ context.Context, in input) (int, error) {
		return in.A + in.B, nil
	})
	if err != nil {
		log.Fatal(err)
	}
	a, err := agent.New(agent.Config{Model: demoModel{}, Tools: []agent.Tool{tool}})
	if err != nil {
		log.Fatal(err)
	}
	result, err := a.Run(context.Background(), agent.Request{Prompt: "What is 2 + 3?"})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Text)
}
