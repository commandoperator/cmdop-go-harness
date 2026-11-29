package anthropic

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"math"
	"strings"

	agent "github.com/commandoperator/cmdop-go-agent"
)

const (
	maxEventBytes = 1 << 20
	maxTextBytes  = 4 << 20
	maxArguments  = 64 << 10
	maxBlocks     = 256
	maxCalls      = 128
)

type accumulator struct {
	started, finishing, seenTool, finalOutput bool
	index                                     int
	current                                   *block
	args                                      strings.Builder
	text                                      strings.Builder
	calls                                     []agent.ToolCall
	ids                                       map[string]bool
	finish                                    string
	usage                                     usage
}

func (a *accumulator) addUsage(u *usage) error {
	if u == nil {
		return nil
	}
	for _, p := range []struct {
		src *int64
		dst **int64
	}{{u.Input, &a.usage.Input}, {u.Output, &a.usage.Output}, {u.CacheRead, &a.usage.CacheRead}, {u.CacheCreate, &a.usage.CacheCreate}} {
		if p.src != nil {
			if *p.src < 0 {
				return ErrProtocol
			}
			v := *p.src
			*p.dst = &v
		}
	}
	return nil
}

func (a *accumulator) textDelta(s string, emit func(string) error) error {
	if s == "" {
		return nil
	}
	// The public history has one text field before its tool calls.
	// Do not silently reorder text interleaved after tool blocks.
	if a.seenTool {
		return ErrUnsupported
	}
	if len(s) > maxTextBytes-a.text.Len() {
		return ErrLimit
	}
	a.text.WriteString(s)
	if emit != nil {
		return emit(s)
	}
	return nil
}

func (a *accumulator) add(e event, emit func(string) error) (bool, error) {
	switch e.Type {
	case "error":
		return false, ErrRemote
	case "ping":
		return false, nil
	case "message_start":
		if a.started || e.Message == nil || e.Message.Role != "assistant" || len(e.Message.Content) != 0 || e.Message.StopReason != "" {
			return false, ErrProtocol
		}
		a.started = true
		return false, a.addUsage(e.Message.Usage)
	case "content_block_start":
		if !a.started || a.finishing || a.current != nil || e.Index == nil || *e.Index != a.index || e.Block == nil {
			return false, ErrProtocol
		}
		if a.index >= maxBlocks {
			return false, ErrLimit
		}
		b := e.Block
		switch b.Type {
		case "text":
			if a.seenTool {
				return false, ErrUnsupported
			}
			a.current = b
			return false, a.textDelta(b.Text, emit)
		case "tool_use":
			if len(a.calls) >= maxCalls || len(b.ID) > 256 || len(b.Name) > 64 || len(b.Input) > maxArguments {
				return false, ErrLimit
			}
			if strings.TrimSpace(b.ID) == "" || strings.TrimSpace(b.Name) == "" || a.ids[b.ID] || !object(string(b.Input)) {
				return false, ErrProtocol
			}
			a.seenTool = true
			a.current = b
			a.args.Reset()
			return false, nil
		default:
			return false, ErrUnsupported
		}
	case "content_block_delta":
		if a.current == nil || e.Index == nil || *e.Index != a.index || e.Delta == nil {
			return false, ErrProtocol
		}
		d := e.Delta
		if a.current.Type == "text" && d.Type == "text_delta" {
			return false, a.textDelta(d.Text, emit)
		}
		if a.current.Type == "tool_use" && d.Type == "input_json_delta" {
			if len(d.Partial) > maxArguments-a.args.Len() {
				return false, ErrLimit
			}
			a.args.WriteString(d.Partial)
			return false, nil
		}
		return false, ErrUnsupported
	case "content_block_stop":
		if a.current == nil || e.Index == nil || *e.Index != a.index {
			return false, ErrProtocol
		}
		b := a.current
		if b.Type == "tool_use" {
			input := string(b.Input)
			if a.args.Len() > 0 {
				var initial map[string]json.RawMessage
				if json.Unmarshal(b.Input, &initial) != nil || len(initial) != 0 {
					return false, ErrProtocol
				}
				input = a.args.String()
			}
			if !object(input) {
				return false, ErrProtocol
			}
			a.calls = append(a.calls, agent.ToolCall{ID: b.ID, Name: b.Name, Arguments: input})
			a.ids[b.ID] = true
		}
		a.current = nil
		a.index++
		return false, nil
	case "message_delta":
		if !a.started || a.current != nil || e.Delta == nil {
			return false, ErrProtocol
		}
		a.finishing = true
		reason := e.Delta.StopReason
		if reason != "" {
			if a.finish != "" && a.finish != reason {
				return false, ErrProtocol
			}
			switch reason {
			case "end_turn", "stop_sequence", "tool_use":
			default:
				return false, ErrIncomplete
			}
			a.finish = reason
		}
		if e.Usage != nil && e.Usage.Output != nil {
			a.finalOutput = true
		}
		return false, a.addUsage(e.Usage)
	case "message_stop":
		if !a.started || a.current != nil || a.finish == "" {
			return false, ErrIncomplete
		}
		return true, nil
	default:
		// New non-content event types may be added by the provider.
		return false, nil
	}
}

func (a *accumulator) result() (agent.ModelResponse, error) {
	if (a.finish == "tool_use") != (len(a.calls) > 0) {
		return agent.ModelResponse{}, ErrProtocol
	}
	if len(a.calls) == 0 && strings.TrimSpace(a.text.String()) == "" {
		return agent.ModelResponse{}, ErrIncomplete
	}
	res := agent.ModelResponse{Text: a.text.String(), ToolCalls: a.calls}
	u := a.usage
	if u.Input != nil && u.Output != nil && a.finalOutput {
		input := *u.Input
		for _, v := range []*int64{u.CacheRead, u.CacheCreate} {
			if v != nil {
				if *v > math.MaxInt64-input {
					return agent.ModelResponse{}, ErrProtocol
				}
				input += *v
			}
		}
		if *u.Output > math.MaxInt64-input {
			return agent.ModelResponse{}, ErrProtocol
		}
		res.Usage = &agent.Usage{InputTokens: input, OutputTokens: *u.Output, TotalTokens: input + *u.Output}
	}
	return res, nil
}

func readStream(ctx context.Context, body io.Reader, emit func(string) error) (agent.ModelResponse, error) {
	a := accumulator{ids: map[string]bool{}}
	r := &io.LimitedReader{R: body, N: maxWireBytes + 1}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4096), maxEventBytes)
	var data strings.Builder
	kind := ""
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return agent.ModelResponse{}, err
		}
		line := sc.Text()
		if line == "" {
			if kind == "error" {
				return agent.ModelResponse{}, ErrRemote
			}
			if data.Len() == 0 {
				kind = ""
				continue
			}
			var e event
			if json.Unmarshal([]byte(data.String()), &e) != nil || e.Type == "" || (kind != "" && e.Type != kind) {
				return agent.ModelResponse{}, ErrProtocol
			}
			done, err := a.add(e, emit)
			if err != nil {
				return agent.ModelResponse{}, err
			}
			if err := ctx.Err(); err != nil {
				return agent.ModelResponse{}, err
			}
			if r.N <= 0 {
				return agent.ModelResponse{}, ErrLimit
			}
			if done {
				return a.result()
			}
			data.Reset()
			kind = ""
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			kind = value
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
	if r.N <= 0 {
		return agent.ModelResponse{}, ErrLimit
	}
	if sc.Err() != nil {
		return agent.ModelResponse{}, ErrTransport
	}
	return agent.ModelResponse{}, ErrIncomplete
}
