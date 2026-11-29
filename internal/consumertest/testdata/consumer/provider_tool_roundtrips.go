package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/providers/anthropic"
	"github.com/commandoperator/cmdop-go-harness/providers/gemini"
	"github.com/commandoperator/cmdop-go-harness/providers/openai"
)

type doubleInput struct {
	Value int `json:"value"`
}

func newDoubleTool() (agent.Tool, error) {
	return agent.NewTool(agent.ToolSpec{
		Name:        "double",
		Description: "Double an integer",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"value":{"type":"integer"}},"required":["value"],"additionalProperties":false}`),
	}, func(_ context.Context, input doubleInput) (int, error) {
		return input.Value * 2, nil
	})
}

func newToolAgent(model agent.Model) (*agent.Agent, error) {
	tool, err := newDoubleTool()
	if err != nil {
		return nil, err
	}
	return agent.New(agent.Config{Model: model, Tools: []agent.Tool{tool}})
}

func runExternalProviderToolCycles() error {
	if err := runOpenAIToolCycle(); err != nil {
		return err
	}
	if err := runAnthropicToolCycle(); err != nil {
		return err
	}
	if err := runGeminiToolCycle(); err != nil {
		return err
	}
	return nil
}

func runOpenAIToolCycle() error {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer fixture-openai-key" {
			http.Error(w, "openai tool-cycle request contract", http.StatusBadRequest)
			return
		}
		var body struct {
			Model    string           `json:"model"`
			Messages []map[string]any `json:"messages"`
			Tools    []map[string]any `json:"tools"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "fixture-model" || len(body.Tools) != 1 {
			http.Error(w, "openai tool-cycle request body", http.StatusBadRequest)
			return
		}
		openAITool, ok := body.Tools[0]["function"].(map[string]any)
		if !ok || openAITool["name"] != "double" || openAITool["parameters"] == nil {
			http.Error(w, "openai tool schema projection", http.StatusBadRequest)
			return
		}
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			if len(body.Messages) != 1 {
				http.Error(w, "openai initial history", 400)
				return
			}
			fmt.Fprint(w,
				"data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"tool_calls\":[{\"index\":0,\"id\":\"double-1\",\"type\":\"function\",\"function\":{\"name\":\"double\",\"arguments\":\"{\\\"value\\\":3}\"}}]}}]}\n\n"+
					"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n"+
					"data: [DONE]\n\n")
		case 2:
			if len(body.Messages) != 3 {
				http.Error(w, "openai tool history length", 400)
				return
			}
			call, ok := body.Messages[1]["tool_calls"].([]any)
			result, resultOK := body.Messages[2]["content"].(string)
			if !ok || len(call) != 1 || body.Messages[2]["role"] != "tool" ||
				body.Messages[2]["tool_call_id"] != "double-1" || !resultOK || result != "6" {
				http.Error(w, "openai assistant/tool result history", 400)
				return
			}
			callRecord, ok := call[0].(map[string]any)
			fn, fnOK := callRecord["function"].(map[string]any)
			if !ok || callRecord["id"] != "double-1" || !fnOK || fn["name"] != "double" || fn["arguments"] != `{"value":3}` {
				http.Error(w, "openai assistant tool call history", 400)
				return
			}
			fmt.Fprint(w,
				"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"openai-tool-ok\"}}]}\n\n"+
					"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"+
					"data: [DONE]\n\n")
		default:
			http.Error(w, "unexpected OpenAI request", 400)
		}
	}))
	defer server.Close()
	client, err := openai.New(openai.Config{BaseURL: server.URL + "/v1", Model: "fixture-model", APIKey: "fixture-openai-key"})
	if err != nil {
		return fmt.Errorf("openai.New tool cycle: %w", err)
	}
	runtime, err := newToolAgent(client)
	if err != nil {
		return err
	}
	result, err := runtime.Run(context.Background(), agent.Request{Prompt: "Double three"})
	if err != nil {
		return fmt.Errorf("openai Agent.Run: %w", err)
	}
	if result.Text != "openai-tool-ok" || result.ToolCalls != 1 || requests.Load() != 2 {
		return fmt.Errorf("openai tool cycle mismatch: text=%q calls=%d requests=%d", result.Text, result.ToolCalls, requests.Load())
	}
	return nil
}

func runAnthropicToolCycle() error {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" ||
			r.Header.Get("x-api-key") != "fixture-anthropic-key" ||
			r.Header.Get("anthropic-version") != "2023-06-01" {
			http.Error(w, "anthropic tool-cycle request contract", http.StatusBadRequest)
			return
		}
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string           `json:"role"`
				Content []map[string]any `json:"content"`
			} `json:"messages"`
			Tools []map[string]any `json:"tools"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "fixture-model" || len(body.Tools) != 1 || body.Tools[0]["name"] != "double" || body.Tools[0]["input_schema"] == nil {
			http.Error(w, "anthropic tool-cycle request body", http.StatusBadRequest)
			return
		}
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			if len(body.Messages) != 1 {
				http.Error(w, "anthropic initial history", 400)
				return
			}
			events := []struct{ kind, data string }{
				{"message_start", `{"type":"message_start","message":{"role":"assistant","content":[],"usage":{"input_tokens":3,"output_tokens":1}}}`},
				{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"double-1","name":"double","input":{"value":3}}}`},
				{"content_block_stop", `{"type":"content_block_stop","index":0}`},
				{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":2}}`},
				{"message_stop", `{"type":"message_stop"}`},
			}
			for _, event := range events {
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.kind, event.data)
			}
			return
		}
		if n == 2 {
			if len(body.Messages) != 3 || body.Messages[1].Role != "assistant" || len(body.Messages[1].Content) != 1 ||
				body.Messages[1].Content[0]["type"] != "tool_use" || body.Messages[1].Content[0]["id"] != "double-1" || body.Messages[1].Content[0]["name"] != "double" ||
				len(body.Messages[2].Content) != 1 ||
				body.Messages[2].Content[0]["type"] != "tool_result" ||
				body.Messages[2].Content[0]["tool_use_id"] != "double-1" ||
				body.Messages[2].Content[0]["content"] != "6" {
				http.Error(w, "anthropic tool_result history", 400)
				return
			}
			events := []struct{ kind, data string }{
				{"message_start", `{"type":"message_start","message":{"role":"assistant","content":[],"usage":{"input_tokens":4,"output_tokens":1}}}`},
				{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
				{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"anthropic-tool-ok"}}`},
				{"content_block_stop", `{"type":"content_block_stop","index":0}`},
				{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`},
				{"message_stop", `{"type":"message_stop"}`},
			}
			for _, event := range events {
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.kind, event.data)
			}
			return
		}
		http.Error(w, "unexpected Anthropic request", 400)
	}))
	defer server.Close()
	client, err := anthropic.New(anthropic.Config{BaseURL: server.URL + "/v1", Model: "fixture-model", APIKey: "fixture-anthropic-key", MaxTokens: 128})
	if err != nil {
		return fmt.Errorf("anthropic.New tool cycle: %w", err)
	}
	runtime, err := newToolAgent(client)
	if err != nil {
		return err
	}
	result, err := runtime.Run(context.Background(), agent.Request{Prompt: "Double three"})
	if err != nil {
		return fmt.Errorf("anthropic Agent.Run: %w", err)
	}
	if result.Text != "anthropic-tool-ok" || result.ToolCalls != 1 || requests.Load() != 2 {
		return fmt.Errorf("anthropic tool cycle mismatch: text=%q calls=%d requests=%d", result.Text, result.ToolCalls, requests.Load())
	}
	return nil
}

func runGeminiToolCycle() error {
	var requests atomic.Int32
	var rejected atomic.Value
	reject := func(w http.ResponseWriter, message string) {
		rejected.Store(message)
		http.Error(w, message, http.StatusBadRequest)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1beta/models/fixture-model:streamGenerateContent" ||
			r.URL.Query().Get("alt") != "sse" || r.URL.Query().Get("key") != "" ||
			r.Header.Get("x-goog-api-key") != "fixture-gemini-key" {
			reject(w, "gemini tool-cycle request contract")
			return
		}
		var body map[string]any
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		if dec.Decode(&body) != nil || body["contents"] == nil {
			reject(w, "gemini tool-cycle request body")
			return
		}
		contents, ok := body["contents"].([]any)
		if !ok {
			reject(w, "gemini contents")
			return
		}
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			if len(contents) != 1 {
				reject(w, "gemini initial history")
				return
			}
			toolset, ok := body["tools"].([]any)
			if !ok || len(toolset) != 1 {
				reject(w, "gemini function declaration missing")
				return
			}
			declarations, ok := toolset[0].(map[string]any)["functionDeclarations"].([]any)
			if !ok || len(declarations) != 1 || declarations[0].(map[string]any)["name"] != "double" || declarations[0].(map[string]any)["parametersJsonSchema"] == nil {
				reject(w, "gemini function schema projection")
				return
			}
			fmt.Fprint(w, `data: {"responseId":"tool-cycle-1","candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"id":"provider-double-1","name":"double","args":{"value":3}},"thoughtSignature":"AQIDBA=="}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}`+"\n\n")
		case 2:
			if len(contents) != 3 {
				reject(w, "gemini tool history length")
				return
			}
			model, ok := contents[1].(map[string]any)
			if !ok || model["role"] != "model" {
				reject(w, "gemini native model history")
				return
			}
			parts, ok := model["parts"].([]any)
			if !ok || len(parts) != 1 {
				reject(w, "gemini native parts")
				return
			}
			part := parts[0].(map[string]any)
			call, ok := part["functionCall"].(map[string]any)
			if !ok || call["id"] != "provider-double-1" || part["thoughtSignature"] != "AQIDBA==" {
				reject(w, "gemini native call/signature replay")
				return
			}
			toolMessage, ok := contents[2].(map[string]any)
			if !ok || toolMessage["role"] != "user" {
				reject(w, "gemini tool result role")
				return
			}
			out, ok := toolMessage["parts"].([]any)
			if !ok || len(out) != 1 {
				reject(w, "gemini function response parts")
				return
			}
			fr, ok := out[0].(map[string]any)["functionResponse"].(map[string]any)
			if !ok {
				reject(w, "gemini function response missing")
				return
			}
			responseMap, ok := fr["response"].(map[string]any)
			if !ok || fr["id"] != "provider-double-1" || fr["name"] != "double" ||
				responseMap["output"] != "6" {
				reject(w, "gemini function response content")
				return
			}
			fmt.Fprint(w, `data: {"responseId":"tool-cycle-2","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"gemini-tool-ok","thoughtSignature":"BQYHCA=="}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":3,"totalTokenCount":8}}`+"\n\n")
		default:
			reject(w, "unexpected Gemini request")
		}
	}))
	defer server.Close()
	client, err := gemini.New(gemini.Config{BaseURL: server.URL + "/v1beta", Model: "fixture-model", APIKey: "fixture-gemini-key", MaxOutputTokens: 128, NativeHistoryScope: "external-consumer-tool-cycle"})
	if err != nil {
		return fmt.Errorf("gemini.New tool cycle: %w", err)
	}
	runtime, err := newToolAgent(client)
	if err != nil {
		return err
	}
	result, err := runtime.Run(context.Background(), agent.Request{Prompt: "Double three"})
	if err != nil {
		return fmt.Errorf("gemini Agent.Run: %w (fixture: %v)", err, rejected.Load())
	}
	if result.Text != "gemini-tool-ok" || result.ToolCalls != 1 || requests.Load() != 2 {
		return fmt.Errorf("gemini tool cycle mismatch: text=%q calls=%d requests=%d", result.Text, result.ToolCalls, requests.Load())
	}
	return nil
}

func stringsPresent(values []any) bool { return len(values) == 1 }
