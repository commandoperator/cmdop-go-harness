# OpenAI-compatible provider

The optional providers/openai package implements streaming text and function
tools via Chat Completions using the official OpenAI Go SDK (v3) for HTTP.
The shared maintained SSE decoder preserves named error events and the raw
[DONE] sentinel. The caller chooses
the endpoint, model and key; there is no implicit configuration or network call
during construction.

Run the example using your own authorized model and endpoint:

```sh
export AGENT_BASE_URL=https://api.openai.com/v1
export AGENT_MODEL=your-model-id
# Supply AGENT_API_KEY through your environment or secret manager.
go run ./examples/openai 'Hello'
```

Other candidate API prefixes: https://openrouter.ai/api/v1,
https://api.deepseek.com, http://localhost:11434/v1. These are protocol
candidates, not a claim of verified live interoperability. Use only a trusted
endpoint and a model that supports the requested operations. An empty key is
allowed for a local unauthenticated endpoint. HTTP is restricted to loopback.
Redirects are refused, requests are not automatically retried by this adapter,
and provider error bodies are not included in errors. A supplied HTTP client's
transport is trusted caller code; by default the request timeout is two minutes.
SDK environment credential/header defaults are not applied; the adapter uses
explicit SDK request options. Total stream bytes, decoded event payloads,
text and tool arguments are bounded; error-body reads are limited to 64 KiB.

The adapter supports a single choice, text deltas, indexed function-call
fragments and optional token usage (Config.IncludeUsage). Streaming must end
with a successful finish reason followed by [DONE]. Interrupted, malformed,
error or truncated responses do not return executable partial tool calls.
Text already delivered to the observer is provisional until completion.
Usage may be absent, especially on interruption; Result.Usage lists reported
steps, not an estimate of the full cost.

For the separate [Responses adapter](responses.md), use NewResponses.
Chat Completions rejects assistant metadata from unsupported native history
formats rather than dropping it.
This Chat Completions adapter does not implement native Anthropic Messages,
Gemini, audio, images or provider-specific reasoning/tool-state protocols.
Reasoning content is not exposed or stored. Observed reasoning with registered
tools is rejected because some providers require additional model-specific
state for subsequent requests. Use a non-thinking model/mode supported by the
endpoint, or a dedicated Model implementation. DeepSeek thinking-mode tools
are not supported in this slice. Other providers can implement agent.Model.

Offline fixtures exercise the wire protocol; the example is compiled but a live
API call is intentionally not part of the default test suite.
