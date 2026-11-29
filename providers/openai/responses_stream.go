package openai

import (
	"context"
	"encoding/json"
	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/internal/providerio"
	"io"
)

func readResponses(ctx context.Context, body io.Reader, emit func(string) error) (agent.ModelResponse, error) {
	return readResponsesNative(ctx, body, emit, nil)
}
func readResponsesNative(ctx context.Context, body io.Reader, emit func(string) error, native *nativeContext) (agent.ModelResponse, error) {
	a := responseProgress{itemIDs: map[string]bool{}, callIDs: map[string]bool{}, native: native != nil}
	r := &io.LimitedReader{R: body, N: maxWireBytes + 1}
	d := providerio.Decoder(r)
	defer d.Close()
	for d.Next() {
		if err := ctx.Err(); err != nil {
			return agent.ModelResponse{}, err
		}
		f := d.Event()
		if r.N <= 0 || len(f.Data) > maxEventBytes {
			return agent.ModelResponse{}, ErrLimit
		}
		if f.Type == "error" {
			return agent.ModelResponse{}, ErrRemote
		}
		if len(f.Data) == 0 {
			continue
		}
		var e responseEvent
		if json.Unmarshal(f.Data, &e) != nil || e.Type == "" || (f.Type != "" && f.Type != e.Type) {
			return agent.ModelResponse{}, ErrProtocol
		}
		done, err := a.add(e, emit)
		if err != nil {
			return agent.ModelResponse{}, err
		}
		if err := ctx.Err(); err != nil {
			return agent.ModelResponse{}, err
		}
		if done {
			res, err := a.result(e.Response.Usage)
			if err != nil {
				return agent.ModelResponse{}, err
			}
			res.Native, err = makeNative(native, e.Response.Output)
			if err != nil {
				return agent.ModelResponse{}, err
			}
			return res, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return agent.ModelResponse{}, err
	}
	if r.N <= 0 {
		return agent.ModelResponse{}, ErrLimit
	}
	if d.Err() != nil {
		return agent.ModelResponse{}, ErrTransport
	}
	return agent.ModelResponse{}, ErrIncomplete
}
