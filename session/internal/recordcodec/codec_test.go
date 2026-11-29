package recordcodec

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	agent "github.com/commandoperator/cmdop-go-harness"
)

func fixture() []agent.Message {
	return []agent.Message{
		{Role: agent.RoleUser, Text: "fixture"},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "one", Name: "read", Arguments: `{ "n":9007199254740993 }`}}, Native: &agent.NativeHistory{Format: "fixture.native", Data: json.RawMessage("{ \"n\":9007199254740993 }\n")}},
		{Role: agent.RoleTool, ToolCallID: "one", Text: "result"},
		{Role: agent.RoleAssistant, Text: "done"},
	}
}

func TestCodecPreservesRepresentation(t *testing.T) {
	messages := fixture()
	code := 0
	report := &agent.VerificationReport{Checks: []agent.CheckResult{{Name: "check", Status: agent.CheckPassed, ExitCode: &code}}}
	data, err := Encode(messages, report, "fixture.native")
	if err != nil {
		t.Fatal(err)
	}
	if messages[1].Native == nil {
		t.Fatal("mutated input")
	}
	got, v, err := Decode(data, "fixture.native")
	if err != nil || !reflect.DeepEqual(got, messages) || !reflect.DeepEqual(v, report) {
		t.Fatal("round trip changed", err)
	}
	again, err := Encode(got, v, "fixture.native")
	if err != nil || !bytes.Equal(data, again) {
		t.Fatal("record representation changed", err)
	}
	// The archive owns the binding to its configured native format.
	got, _, err = Decode(data, "other")
	if err != nil || got[1].Native.Format != "other" || !bytes.Equal(got[1].Native.Data, messages[1].Native.Data) {
		t.Fatal(err)
	}
	if _, _, err = Decode(data, ""); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
}
func TestCodecRejectsInvalidRecords(t *testing.T) {
	for _, raw := range []string{"", `{"version":2,"messages":[]}`, `{"version":1,"messages":[]}`, `{"version":1,"messages":[],"unknown":true}`, `{} {}`, string([]byte{0xff})} {
		if _, _, err := Decode([]byte(raw), ""); !errors.Is(err, ErrCorrupt) {
			t.Fatal(err)
		}
	}
	if _, err := Encode(nil, nil, ""); !errors.Is(err, ErrIncomplete) {
		t.Fatal(err)
	}
	m := fixture()
	if _, err := Encode(m, nil, ""); !errors.Is(err, ErrIncomplete) {
		t.Fatal(err)
	}
	m[0].Text = strings.Repeat("x", MaxBytes+1)
	if _, err := Encode(m, nil, "fixture.native"); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}
