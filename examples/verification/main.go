package main

import (
	"context"
	"errors"
	"fmt"
	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/tools/verify"
	"log"
)

type demoModel struct{}

func (demoModel) Complete(context.Context, agent.ModelRequest, func(string) error) (agent.ModelResponse, error) {
	return agent.ModelResponse{Text: "The project is ready."}, nil
}

func main() {
	suite, err := verify.New(verify.Config{Checks: []verify.Check{
		{Name: "example-check", Run: func(context.Context) (verify.Outcome, error) {
			return verify.Outcome{Passed: false}, nil
		}},
	}})
	if err != nil {
		log.Fatal(err)
	}
	a, err := agent.New(agent.Config{Model: demoModel{}, FinalVerifier: suite})
	if err != nil {
		log.Fatal(err)
	}
	r, err := a.Run(context.Background(), agent.Request{Prompt: "Check the project"})
	if !errors.Is(err, agent.ErrVerificationFailed) || r.Verification == nil {
		log.Fatalf("unexpected result: %v", err)
	}
	fmt.Printf("Final gate: %s (model's claim was not accepted)\n", r.Verification.Checks[0].Status)
}
