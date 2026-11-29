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

This intentionally narrow subset supports sequential assistant text
items followed by completed direct function calls. It rejects reasoning
items, phase-labelled messages, annotations, refusal content, interleaved
output items, hosted tools, programmatic/async/namespaced calls and other
native content not representable in the common history. The currently
supported subset is **not suitable for reasoning models that require native
reasoning state replay**. Native state support requires a separate history
contract. Select a model compatible with this subset. No model-specific
live compatibility has been verified. Chat Completions remains available.

Tests use synthetic HTTP/SSE fixtures, including multi-tool replay, exact
schema numbers, errors, incomplete streams and cancellation. No live
credentials or paid API requests are used by the default tests.
