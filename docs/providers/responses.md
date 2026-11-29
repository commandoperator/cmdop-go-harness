# OpenAI Responses provider (development preview)

The OpenAI package also exposes NewResponses, an optional stateless text
and client-function adapter. It uses official OpenAI Go SDK request types
and the same explicit bounded HTTP transport as Chat Completions.

```go
model, err := openai.NewResponses(openai.ResponsesConfig{
    BaseURL: "https://api.openai.com/v1",
    Model: modelID,
    APIKey: apiKey,
    MaxOutputTokens: 1024,
})
// Check err, then supply model as agent.Config.Model.
```

Run the live example only with your own authorized endpoint and model:

```sh
export AGENT_BASE_URL=https://api.openai.com/v1
export AGENT_MODEL=your-compatible-model-id
# Supply AGENT_API_KEY securely.
go run ./examples/responses 'Hello'
```

The adapter explicitly sends store=false, background=false and disabled
truncation. No previous_response_id or server-side conversation object is
used. This is not a claim of zero data retention: provider-side processing
and retention policies are separate. The portable history is replayed as
messages, function_call and function_call_output items. Function output
uses the call_id, not the output item id. Failed tools return an error
object encoded in the output string. Only registered client functions are
advertised; strict=false preserves the caller schema rather than asking
the provider to normalize it. The final request preserves original schema JSON
rather than rounded SDK generic-map numbers. Local validation remains enforced.

A successful response must contain response.created, complete output items
and response.completed with matching response id, completed status and
matching final output. Text/argument deltas, done events and final items
must agree. Missing or invalid lifecycle events, unexpected content and
incomplete/failed responses return no executable partial calls. Incremental
visible text remains provisional until completion. Usage is reported only
when the terminal response supplies all three nonnegative counts.

By default the adapter supports sequential assistant text followed by
direct function calls. It rejects native reasoning and phase-labelled
messages unless the caller enables the experimental native-history mode.

### Same-provider native history (experimental)

Set `NativeHistoryScope` to a non-secret label identifying one trusted
provider account and conversation context. Start with a fresh conversation.
Keep the same model, endpoint, scope and unmodified preceding history;
continue with the returned Result.Messages. The adapter requests encrypted
reasoning items and retains the completed output items, including supported
assistant phases, as sensitive assistant metadata. It does not emit
reasoning data as text or events. Only the same configured context can
use that metadata through this adapter. The label is a caller convention,
not an authentication or integrity mechanism. Do not reuse labels between
accounts, log metadata or forward it to other providers. The caller is
responsible for storage and retention.

This first native subset accepts encrypted reasoning items with empty
summaries, sequential text items (including commentary/final_answer phase)
and direct function calls. It requires the completed items to agree with
the final response and the visible/tool projection. It rejects plaintext
reasoning content, nonempty reasoning summaries, interleaved output items,
text after tool calls, annotations, refusal content, hosted tools and
programmatic/async/namespaced calls. It does not cover every reasoning
model or event sequence. No live model compatibility has been verified.
Chat Completions remains available for its own supported subset.

Tests use synthetic HTTP/SSE fixtures, including multi-tool replay, exact
schema numbers, errors, incomplete streams and cancellation. No live
credentials or paid API requests are used by the default tests.
