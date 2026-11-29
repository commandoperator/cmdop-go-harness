// Example makes a live request only when explicitly run with caller configuration.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/providers/openai"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run ./examples/responses 'prompt'")
	}
	model, err := openai.NewResponses(openai.ResponsesConfig{BaseURL: os.Getenv("AGENT_BASE_URL"), Model: os.Getenv("AGENT_MODEL"), APIKey: os.Getenv("AGENT_API_KEY"), MaxOutputTokens: 1024})
	if err != nil {
		log.Fatal(err)
	}
	a, err := agent.New(agent.Config{Model: model})
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, err = a.Run(ctx, agent.Request{Prompt: os.Args[1], OnEvent: func(e agent.Event) error {
		if e.Kind == agent.EventText {
			fmt.Print(e.Text)
		}
		return nil
	}})
	fmt.Println()
	if err != nil {
		log.Fatal(err)
	}
}
