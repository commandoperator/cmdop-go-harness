package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func newSchemaTool(t *testing.T, raw string, calls *atomic.Int32) Tool {
	t.Helper()
	tool, err := NewTool(ToolSpec{Name: "schema_test", Description: "Test schema", InputSchema: json.RawMessage(raw)}, func(_ context.Context, value map[string]any) (bool, error) {
		calls.Add(1)
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func TestToolSchemaValidation(t *testing.T) {
	var calls atomic.Int32
	tool := newSchemaTool(t, `{"type":"object","properties":{"mode":{"enum":["read","write"]},"count":{"type":"integer","minimum":1,"maximum":5},"nested":{"$ref":"#/$defs/item"},"tags":{"type":"array","items":{"type":"string","minLength":2},"uniqueItems":true}},"required":["mode","count","nested"],"additionalProperties":false,"$defs":{"item":{"type":"object","properties":{"name":{"type":"string","minLength":1}},"required":["name"],"additionalProperties":false}}}`, &calls)
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{`{"mode":"read","count":1,"nested":{"name":"ok"}}`, true},
		{`{"mode":"read","count":null,"nested":{"name":"ok"}}`, false},
		{`{"mode":"read","count":1.5,"nested":{"name":"ok"}}`, false},
		{`{"mode":"read","count":6,"nested":{"name":"ok"}}`, false},
		{`{"mode":"read","count":1,"nested":{"name":"ok","extra":true}}`, false},
		{`{"mode":"read","count":1,"nested":{"name":""}}`, false},
		{`{"mode":"other","count":1,"nested":{"name":"ok"}}`, false},
		{`{"mode":"read","count":1,"nested":{"name":"ok"},"tags":["xx","xx"]}`, false},
		{`{"mode":"read","count":1,"nested":{"name":"ok"},"tags":["x"]}`, false},
		{`{"mode":"read","count":1,"Count":6,"nested":{"name":"ok"}}`, false},
		{`{"mode":"read","count":1,"nested":{"name":"ok"},"extra":"private-input"}`, false},
	} {
		got, failed := tool.invoke(context.Background(), tc.raw)
		if failed == tc.valid || strings.Contains(got, "private-input") {
			t.Errorf("valid=%t failed=%t result=%q", tc.valid, failed, got)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("handler executed %d times", calls.Load())
	}
}

func TestExactSchemaNumbersAndGoMap(t *testing.T) {
	var got any
	tool, err := NewTool(ToolSpec{Name: "exact", Description: "Exact integer", InputSchema: json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer","const":9007199254740993}},"required":["n"]}`)}, func(_ context.Context, value map[string]any) (bool, error) { got = value["n"]; return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, failed := tool.invoke(context.Background(), `{"n":9007199254740992}`); !failed {
		t.Fatal("adjacent integer accepted")
	}
	if _, failed := tool.invoke(context.Background(), `{"n":9007199254740993}`); failed {
		t.Fatal("exact integer rejected")
	}
	if got != json.Number("9007199254740993") {
		t.Fatalf("typed decode rounded number: %T %v", got, got)
	}
}

func TestSchemaResourcePolicy(t *testing.T) {
	for _, raw := range []string{
		`{"type":"object","$ref":"https://example.invalid/external"}`,
		`{"type":"object","$ref":"file:///tmp/external-schema.json"}`,
		`{"type":"object","$schema":"https://example.invalid/draft"}`,
		`{"type":"object","required":"name"}`,
		`{"type":"array"}`,
		`{"type":"object","properties":{"n":{"maximum":1e999999999}}}`,
		`{"type":"object","type":"object"}`,
	} {
		_, err := NewTool(ToolSpec{Name: "bad", Description: "Bad schema", InputSchema: json.RawMessage(raw)}, func(context.Context, map[string]any) (bool, error) { return true, nil })
		if err == nil {
			t.Errorf("accepted invalid schema %s", raw)
		}
		if err != nil && strings.Contains(err.Error(), "external-schema.json") {
			t.Fatal("raw resource path exposed")
		}
	}
}

func TestArgumentResourceLimits(t *testing.T) {
	var calls atomic.Int32
	tool := newSchemaTool(t, `{"type":"object"}`, &calls)
	for _, raw := range []string{
		`{"n":1e999999999}`,
		`{"n":1e-999999999}`,
		`{"n":` + strings.Repeat("9", 129) + `}`,
		`{"n":` + strings.Repeat("[", 65) + "0" + strings.Repeat("]", 65) + `}`,
		`{"a":[` + strings.Repeat("0,", 8192) + `0]}`,
		`{"x":{"a":1,"A":2}}`,
		`{"x":{"K":1,"K":2}}`,
		`{"x":"` + string([]byte{0xff}) + `"}`,
	} {
		if _, failed := tool.invoke(context.Background(), raw); !failed {
			t.Error("excessive or ambiguous input accepted")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("handler executed")
	}
}

func TestSchemaCompiledOnceAndShared(t *testing.T) {
	var calls atomic.Int32
	raw := json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer","minimum":1}},"required":["n"]}`)
	tool, err := NewTool(ToolSpec{Name: "shared", Description: "Shared schema", InputSchema: raw}, func(context.Context, map[string]any) (bool, error) { calls.Add(1); return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	raw[0] = '!'
	if tool.spec.InputSchema[0] != '{' {
		t.Fatal("schema alias")
	}
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			if _, failed := tool.invoke(context.Background(), fmt.Sprintf("{\"n\":%d}", i+1)); failed {
				t.Error("valid input rejected")
			}
			if _, failed := tool.invoke(context.Background(), "{\"n\":0}"); !failed {
				t.Error("invalid input accepted")
			}
		})
	}
	wg.Wait()
	if calls.Load() != 32 {
		t.Fatalf("calls=%d", calls.Load())
	}
}
