package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	agent "github.com/commandoperator/cmdop-go-harness"
	"github.com/commandoperator/cmdop-go-harness/providers/anthropic"
	"github.com/commandoperator/cmdop-go-harness/providers/gemini"
	"github.com/commandoperator/cmdop-go-harness/providers/openai"
)

func consumerRequest() agent.ModelRequest {
	return agent.ModelRequest{Messages: []agent.Message{{Role: agent.RoleUser, Text: "ping"}}}
}

func checkResponse(name string, got agent.ModelResponse, err error, want string) error {
	if err != nil {
		return fmt.Errorf("%s Complete: %w", name, err)
	}
	if got.Text != want {
		return fmt.Errorf("%s response text %q, want %q", name, got.Text, want)
	}
	return nil
}

func runProviderAdapters() error {
	ctx := context.Background()

	openAIServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer fixture-openai-key" ||
			!strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			http.Error(w, "incorrect OpenAI request contract", http.StatusBadRequest)
			return
		}
		var body struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "fixture-model" || !body.Stream {
			http.Error(w, "incorrect OpenAI request body", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w,
			"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"openai-ok\"}}]}\n\n"+
				"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"+
				"data: [DONE]\n\n")
	}))
	defer openAIServer.Close()

	openAI, err := openai.New(openai.Config{
		BaseURL: openAIServer.URL + "/v1", Model: "fixture-model", APIKey: "fixture-openai-key",
	})
	if err != nil {
		return fmt.Errorf("openai.New: %w", err)
	}
	response, err := openAI.Complete(ctx, consumerRequest(), nil)
	if err := checkResponse("openai", response, err, "openai-ok"); err != nil {
		return err
	}

	anthropicServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" ||
			r.Header.Get("x-api-key") != "fixture-anthropic-key" ||
			r.Header.Get("anthropic-version") != "2023-06-01" {
			http.Error(w, "incorrect Anthropic request contract", http.StatusBadRequest)
			return
		}
		var body struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "fixture-model" || !body.Stream {
			http.Error(w, "incorrect Anthropic request body", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		events := []struct{ kind, data string }{
			{"message_start", `{"type":"message_start","message":{"role":"assistant","content":[],"usage":{"input_tokens":2,"output_tokens":0}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"anthropic-ok"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`},
			{"message_stop", `{"type":"message_stop"}`},
		}
		for _, event := range events {
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.kind, event.data)
		}
	}))
	defer anthropicServer.Close()

	anthropicClient, err := anthropic.New(anthropic.Config{
		BaseURL: anthropicServer.URL + "/v1", Model: "fixture-model",
		APIKey: "fixture-anthropic-key", MaxTokens: 64,
	})
	if err != nil {
		return fmt.Errorf("anthropic.New: %w", err)
	}
	response, err = anthropicClient.Complete(ctx, consumerRequest(), nil)
	if err := checkResponse("anthropic", response, err, "anthropic-ok"); err != nil {
		return err
	}

	geminiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1beta/models/fixture-model:streamGenerateContent" ||
			r.URL.Query().Get("alt") != "sse" || r.URL.Query().Get("key") != "" ||
			r.Header.Get("x-goog-api-key") != "fixture-gemini-key" {
			http.Error(w, "incorrect Gemini request contract", http.StatusBadRequest)
			return
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["contents"] == nil {
			http.Error(w, "incorrect Gemini request body", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"responseId":"fixture-response","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"gemini-ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`+"\n\n")
	}))
	defer geminiServer.Close()

	geminiClient, err := gemini.New(gemini.Config{
		BaseURL: geminiServer.URL + "/v1beta", Model: "fixture-model",
		APIKey: "fixture-gemini-key", MaxOutputTokens: 128,
		NativeHistoryScope: "external-consumer-fixture",
	})
	if err != nil {
		return fmt.Errorf("gemini.New: %w", err)
	}
	response, err = geminiClient.Complete(ctx, consumerRequest(), nil)
	if err := checkResponse("gemini", response, err, "gemini-ok"); err != nil {
		return err
	}
	return nil
}
