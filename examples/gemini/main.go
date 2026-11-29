// Live example; requires explicit authorized endpoint, model and key.
package main

import (
	"context"
	"fmt"
	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/providers/gemini"
	"log"
	"os"
	"time"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run ./examples/gemini 'prompt'")
	}
	model, err := gemini.New(gemini.Config{BaseURL: os.Getenv("AGENT_BASE_URL"), Model: os.Getenv("AGENT_MODEL"), APIKey: os.Getenv("AGENT_API_KEY"), MaxOutputTokens: 1024, NativeHistoryScope: "example"})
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
