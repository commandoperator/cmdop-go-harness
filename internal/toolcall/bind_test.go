package toolcall

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestBoundedJSON(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{`{"n":9007199254740993}`, true},
		{`{"n":1e512}`, true},
		{`{"n":1e513}`, false},
		{`{"n":1,"N":2}`, false},
		{`{"K":1,"K":2}`, false},
		{`{} {}`, false},
		{`{"n":` + strings.Repeat("9", 129) + "}", false},
		{strings.Repeat(" ", MaxBytes) + "{}", false},
	} {
		if got := boundedToolJSON(tc.raw); got != tc.valid {
			t.Errorf("unexpected guard result for input length %d: %v", len(tc.raw), got)
		}
	}
}

func TestBindContract(t *testing.T) {
	calls := 0
	invoke, err := Bind(json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer","const":9007199254740993}},"required":["n"],"additionalProperties":false}`), func(_ context.Context, in map[string]any) (any, error) {
		calls++
		if in["n"] != json.Number("9007199254740993") {
			t.Fatal("rounded value")
		}
		return nil, errors.New("private fixture")
	}, func(error) string { return "redacted" })
	if err != nil {
		t.Fatal(err)
	}
	if got, failed := invoke(context.Background(), `{"n":9007199254740992}`); !failed || calls != 0 || got != "invalid tool arguments: input does not match the tool schema" {
		t.Fatal(got, failed, calls)
	}
	if got, failed := invoke(context.Background(), `{"n":9007199254740993}`); !failed || calls != 1 || got != "redacted" {
		t.Fatal(got, failed, calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, failed := invoke(ctx, `{"n":9007199254740993}`); !failed || calls != 1 || got != "tool execution canceled" {
		t.Fatal(got, failed, calls)
	}
}
