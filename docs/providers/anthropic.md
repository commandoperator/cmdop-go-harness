# Anthropic Messages provider

The optional `providers/anthropic` package implements native streaming Messages
for text and caller-registered function tools using the official Anthropic Go SDK
(v2). No CMDOP service is required. Configure an explicit API prefix, model, key and positive maximum
output token count. Construction does not connect to the service.

```sh
export AGENT_MODEL=your-claude-model-id
# Supply ANTHROPIC_API_KEY securely through the environment.
go run ./examples/anthropic 'Hello'
```

The client accepts HTTPS or loopback HTTP, does not follow redirects or
automatically retry requests, and does not include remote error bodies in
returned errors. SDK credential discovery, automatic retries and SDK tracing
are disabled. A supplied HTTP transport is trusted caller code. The adapter
keeps the established API version 2023-06-01 and X-Api-Key authentication for
compatibility, using the SDK's raw request and SSE decoding APIs. The newer
API version and native content history require a separate migration. The
adapter bounds total stream bytes, individual decoded SSE payloads, text and
tool arguments; error response reads are capped at 64 KiB.

A completed tool turn returns all corresponding tool results in one user
message, including an error flag for failures. The adapter assembles input JSON
deltas and requires complete blocks, a successful stop reason and message_stop.
Unfinished or unsupported responses cannot return executable partial calls.
Streamed text is provisional until completion. Usage maps reported input,
cache-read and cache-creation counts into total input tokens; output is the
latest cumulative output count from message_delta. Missing input or final output counts mean unknown.

This slice supports text followed by client-tool calls. Unsupported native
history attachments from other adapters are rejected. Thinking/signature
blocks, server-side tools, non-text content, and text interleaved after a tool
block are not representable in the current portable history and are rejected
rather than silently discarded or reordered. Select a model/mode compatible
with this subset. Max-token truncation and refusal are incomplete responses.

Protocol behavior is tested with local HTTP fixtures. Real model/API
interoperability has not been verified, and the live example is not part of
the default test suite.
