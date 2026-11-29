package gemini

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"strings"

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/internal/providerio"
	"google.golang.org/genai"
)

type usage struct {
	Prompt     *int64 `json:"promptTokenCount"`
	Candidates *int64 `json:"candidatesTokenCount"`
	Thoughts   *int64 `json:"thoughtsTokenCount"`
	ToolInput  *int64 `json:"toolUsePromptTokenCount"`
	Total      *int64 `json:"totalTokenCount"`
}
type candidate struct {
	Index             int                `json:"index"`
	Content           *rawContent        `json:"content"`
	Finish            genai.FinishReason `json:"finishReason"`
	ContinuationToken string             `json:"continuationToken"`
	Grounding         json.RawMessage    `json:"groundingMetadata"`
	Citations         json.RawMessage    `json:"citationMetadata"`
	URLContext        json.RawMessage    `json:"urlContextMetadata"`
}
type chunk struct {
	Candidates     []candidate     `json:"candidates"`
	Error          json.RawMessage `json:"error"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	Usage      *usage `json:"usageMetadata"`
	ResponseID string `json:"responseId"`
}

func present(raw json.RawMessage) bool {
	return len(raw) > 0 && strings.TrimSpace(string(raw)) != "null"
}

func (u *usage) result() (*agent.Usage, error) {
	if u == nil {
		return nil, nil
	}
	for _, v := range []*int64{u.Prompt, u.Candidates, u.Thoughts, u.ToolInput, u.Total} {
		if v != nil && *v < 0 {
			return nil, ErrProtocol
		}
	}
	if u.Prompt == nil || u.Candidates == nil || u.Total == nil {
		return nil, nil
	}
	in, out := *u.Prompt, *u.Candidates
	if u.ToolInput != nil {
		if *u.ToolInput > math.MaxInt64-in {
			return nil, ErrProtocol
		}
		in += *u.ToolInput
	}
	if u.Thoughts != nil {
		if *u.Thoughts > math.MaxInt64-out {
			return nil, ErrProtocol
		}
		out += *u.Thoughts
	}
	return &agent.Usage{InputTokens: in, OutputTokens: out, TotalTokens: *u.Total}, nil
}

func (c *Client) readStream(ctx context.Context, body io.Reader, emit func(string) error) (agent.ModelResponse, error) {
	r := &io.LimitedReader{R: body, N: maxWireBytes + 1}
	d := providerio.Decoder(r)
	defer d.Close()
	p := newProjection()
	native := nativePayload{Context: c.context}
	nativeBytes := 0
	stop := false
	responseID := ""
	var lastUsage *agent.Usage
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
		if f.Type != "" && f.Type != "message" {
			return agent.ModelResponse{}, ErrUnsupported
		}
		var e chunk
		if json.Unmarshal(f.Data, &e) != nil {
			return agent.ModelResponse{}, ErrProtocol
		}
		if present(e.Error) {
			return agent.ModelResponse{}, ErrRemote
		}
		if e.PromptFeedback != nil && e.PromptFeedback.BlockReason != "" && e.PromptFeedback.BlockReason != "BLOCKED_REASON_UNSPECIFIED" {
			return agent.ModelResponse{}, ErrIncomplete
		}
		if e.ResponseID != "" {
			if responseID != "" && responseID != e.ResponseID {
				return agent.ModelResponse{}, ErrProtocol
			}
			responseID = e.ResponseID
		}
		if e.Usage != nil {
			u, err := e.Usage.result()
			if err != nil {
				return agent.ModelResponse{}, err
			}
			lastUsage = u
		}
		if len(e.Candidates) == 0 {
			if e.Usage == nil {
				return agent.ModelResponse{}, ErrProtocol
			}
			continue
		}
		if stop || len(e.Candidates) != 1 {
			return agent.ModelResponse{}, ErrProtocol
		}
		v := e.Candidates[0]
		if v.Index != 0 {
			return agent.ModelResponse{}, ErrProtocol
		}
		if v.ContinuationToken != "" || present(v.Grounding) || present(v.Citations) || present(v.URLContext) {
			return agent.ModelResponse{}, ErrUnsupported
		}
		if v.Content != nil {
			if v.Content.Role != "" && v.Content.Role != "model" {
				return agent.ModelResponse{}, ErrProtocol
			}
			for _, part := range v.Content.Parts {
				if len(native.Parts) >= maxParts || len(part) > maxNativeBytes-nativeBytes {
					return agent.ModelResponse{}, ErrLimit
				}
				s, err := p.add(part, "", false, c.allowUnsigned)
				if err != nil {
					return agent.ModelResponse{}, err
				}
				native.Parts = append(native.Parts, part)
				nativeBytes += len(part)
				if s != "" && emit != nil {
					if err := emit(s); err != nil {
						return agent.ModelResponse{}, err
					}
				}
				if err := ctx.Err(); err != nil {
					return agent.ModelResponse{}, err
				}
			}
		}
		switch v.Finish {
		case "", genai.FinishReasonUnspecified:
		case genai.FinishReasonStop:
			stop = true
		default:
			return agent.ModelResponse{}, ErrIncomplete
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
	if !stop || (strings.TrimSpace(p.text.String()) == "" && len(p.calls) == 0) {
		return agent.ModelResponse{}, ErrIncomplete
	}
	res := agent.ModelResponse{Text: p.text.String(), Usage: lastUsage}
	for _, call := range p.calls {
		native.CallIDs = append(native.CallIDs, call.call.ID)
		res.ToolCalls = append(res.ToolCalls, call.call)
	}
	data, err := json.Marshal(native)
	if err != nil {
		return agent.ModelResponse{}, ErrProtocol
	}
	if len(data) > maxNativeBytes {
		return agent.ModelResponse{}, ErrLimit
	}
	res.Native = &agent.NativeHistory{Format: nativeFormat, Data: data}
	return res, nil
}
