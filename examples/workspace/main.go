// Offline example: use a caller-selected temporary workspace without a model API.
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/commandoperator/cmdop-go-harness/workspace"
)

func main() {
	dir, err := os.MkdirTemp("", "go-agent-example-*")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	w, err := workspace.Open(dir, workspace.Config{Writable: true})
	if err != nil {
		log.Fatal(err)
	}
	defer w.Close()
	ctx := context.Background()
	_, err = w.Create(ctx, "hello.txt", "hello\n")
	if err != nil {
		log.Fatal(err)
	}
	s, err := w.Read(ctx, "hello.txt")
	if err != nil {
		log.Fatal(err)
	}
	_, err = w.Edit(ctx, s.Path, s.Revision, "hello", "hello, Go")
	if err != nil {
		log.Fatal(err)
	}
	s, err = w.Read(ctx, "hello.txt")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(s.Content)
}
