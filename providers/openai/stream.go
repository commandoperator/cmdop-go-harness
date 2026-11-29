package openai

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"

	agent "github.com/commandoperator/cmdop-go-agent"
)

const (
	maxEventBytes = 1 << 20
	maxTextBytes  = 4 << 20
	maxCalls      = 128
	maxArguments  = 64 << 10
)

type toolAccumulator struct{ id, name, args strings.Builder }

type accumulator struct {
	text      strings.Builder
	calls     map[int]*toolAccumulator
	finish    string
	usage     *agent.Usage
	reasoning bool
	hasTools  bool
}

func (a *accumulator) add(c chunk, emit func(string) error) error {
	if present(c.Error) {
		return ErrRemote
	}
	if c.Usage != nil {
		if c.Usage.InputTokens < 0 || c.Usage.OutputTokens < 0 || c.Usage.TotalTokens < 0 {
			return ErrProtocol
		}
		u := agent.Usage{InputTokens: c.Usage.InputTokens, OutputTokens: c.Usage.OutputTokens, TotalTokens: c.Usage.TotalTokens}
		a.usage = &u
	}
	if len(c.Choices) > 1 {
		return ErrProtocol
	}
	if len(c.Choices) == 0 {
		return nil
	}
	ch := c.Choices[0]
	if ch.Index == nil || *ch.Index != 0 || a.finish != "" {
		return ErrProtocol
	}
	d := ch.Delta
	if d.Role != "" && d.Role != "assistant" {
		return ErrProtocol
	}
	if d.Refusal != "" || present(d.FunctionCall) || present(d.Audio) {
		return ErrUnsupported
	}
	if d.Reasoning != "" || d.ReasoningContent != "" || (present(d.ReasoningDetails) && string(d.ReasoningDetails) != "[]" && string(d.ReasoningDetails) != "{}") {
		a.reasoning = true
	}
	if len(d.Content) > maxTextBytes-a.text.Len() {
		return ErrLimit
	}
	if d.Content != "" {
		a.text.WriteString(d.Content)
		if emit != nil {
			if err := emit(d.Content); err != nil {
				return err
			}
		}
	}
	for _, td := range d.ToolCalls {
		if td.Index == nil || *td.Index < 0 || *td.Index >= maxCalls ||
			(td.Type != "" && td.Type != "function") {
			return ErrProtocol
		}
		i := *td.Index
		tc := a.calls[i]
		if tc == nil {
			tc = &toolAccumulator{}
			a.calls[i] = tc
		}
		if len(td.ID) > 256-tc.id.Len() || len(td.Function.Name) > 64-tc.name.Len() || len(td.Function.Arguments) > maxArguments-tc.args.Len() {
			return ErrLimit
		}
		tc.id.WriteString(td.ID)
		tc.name.WriteString(td.Function.Name)
		tc.args.WriteString(td.Function.Arguments)
	}
	if ch.FinishReason != "" {
		switch ch.FinishReason {
		case "stop", "tool_calls":
			a.finish = ch.FinishReason
		default:
			return ErrIncomplete
		}
	}
	return nil
}

func (a *accumulator) final() (agent.ModelResponse, error) {
	if a.finish == "" {
		return agent.ModelResponse{}, ErrIncomplete
	}
	// Some reasoning protocols require opaque prior reasoning to be carried
	// into the next tool turn; this text-only adapter cannot promise that.
	if a.reasoning && a.hasTools {
		return agent.ModelResponse{}, ErrUnsupported
	}
	if (a.finish == "tool_calls") != (len(a.calls) > 0) {
		return agent.ModelResponse{}, ErrProtocol
	}
	res := agent.ModelResponse{Text: a.text.String(), Usage: a.usage}
	ids := make(map[string]bool)
	for i := 0; i < len(a.calls); i++ {
		part, ok := a.calls[i]
		if !ok {
			return agent.ModelResponse{}, ErrProtocol
		}
		tc := agent.ToolCall{ID: part.id.String(), Name: part.name.String(), Arguments: part.args.String()}
		if strings.TrimSpace(tc.ID) == "" || strings.TrimSpace(tc.Name) == "" || ids[tc.ID] {
			return agent.ModelResponse{}, ErrProtocol
		}
		ids[tc.ID] = true
		res.ToolCalls = append(res.ToolCalls, tc)
	}
	if len(res.ToolCalls) == 0 && strings.TrimSpace(res.Text) == "" {
		return agent.ModelResponse{}, ErrIncomplete
	}
	return res, nil
}

// readStream processes only complete SSE events. EOF without [DONE] is a
// failed completion even after a finish_reason; tool effects must not start.
func readStream(ctx context.Context, body io.Reader, hasTools bool, emit func(string) error) (agent.ModelResponse, error) {
	a := accumulator{calls: make(map[int]*toolAccumulator), hasTools: hasTools}
	reader := &io.LimitedReader{R: body, N: maxWireBytes + 1}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), maxEventBytes)
	var data strings.Builder
	event := ""
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return agent.ModelResponse{}, err
		}
		line := scanner.Text()
		if line == "" {
			if event == "error" {
				return agent.ModelResponse{}, ErrRemote
			}
			if data.Len() == 0 {
				event = ""
				continue
			}
			payload := strings.TrimSpace(data.String())
			if payload == "[DONE]" {
				if reader.N <= 0 {
					return agent.ModelResponse{}, ErrLimit
				}
				return a.final()
			}
			var c chunk
			if err := json.Unmarshal([]byte(payload), &c); err != nil || len(payload) == 0 || payload[0] != '{' {
				return agent.ModelResponse{}, ErrProtocol
			}
			if err := a.add(c, emit); err != nil {
				return agent.ModelResponse{}, err
			}
			data.Reset()
			event = ""
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			event = value
		case "data":
			if len(value)+1 > maxEventBytes-data.Len() {
				return agent.ModelResponse{}, ErrLimit
			}
			data.WriteString(value)
			data.WriteByte('\n')
		}
	}
	if err := ctx.Err(); err != nil {
		return agent.ModelResponse{}, err
	}
	if reader.N <= 0 {
		return agent.ModelResponse{}, ErrLimit
	}
	if scanner.Err() != nil {
		return agent.ModelResponse{}, ErrTransport
	}
	return agent.ModelResponse{}, ErrIncomplete
}
