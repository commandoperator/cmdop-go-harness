# Runtime contracts

The agent runs in the caller's process. Supply a Model and optionally register
typed tools with NewTool. The core does not discover credentials, access files,
start subprocesses or connect to services on its own.

Model.Complete accepts a context, a copied conversation and tool schemas.
Its emit callback accepts incremental visible text. The model must invoke it
serially, synchronously, and stop on cancellation or an error. The final
response supplies the authoritative text and tool calls.

Run accepts a prompt and optional completed prior conversation; use
Result.Messages to continue after a successful run. Partial history after
failure is diagnostic evidence. An incomplete prior turn is rejected rather
than silently retried. The core does not persist history automatically or recover side effects.
The optional [local conversation archive](conversations.md) stores only
caller-supplied successful completed results.

An optional NativeHistoryModel declares one format for assistant-only native
provider data. The core deep-copies this data in both directions, rejects
unsupported formats and non-assistant attachments before a model call, and
bounds it to 1 MiB per message and 8 MiB per run. Invalid returned attachments
stop the run before tools execute. This data is sensitive caller-owned
history, not tool authority or a cross-provider session. Do not log or edit
it; preserve the preceding conversation and use only the same trusted
provider context. Built-in adapters that do not support the format reject it.
The declaring model must validate its context and payload before sending it.
No automatic persistence is provided.

Tools are caller-owned operations. Arguments must be a JSON object with a
maximum encoded size of 64 KiB. NewTool compiles the caller-supplied object
schema once using jsonschema/v6 and validates each input before typed decoding.
The default schema dialect is Draft 2020-12; references may resolve within the
provided schema and bundled standard metaschemas, never through external files
or the network. Format and content assertions follow the validator's default
vocabulary behavior; schemas are trusted application configuration, not model
input. Validation is synchronous and does not promise a hard CPU deadline for
arbitrarily complex schemas.

The JSON guard rejects invalid UTF-8, duplicate or case-fold-colliding object
members, nesting beyond 64 levels, more than 8192 JSON tokens, and numeric
literals exceeding 128 bytes or an exponent outside -512 to +512. Schema
validation preserves exact JSON numbers. Typed decoding additionally rejects
unknown struct fields and type mismatches; untyped Go values receive json.Number
rather than float64. Prefer closed schemas (additionalProperties: false) for
typed objects, since Go struct field matching is case-insensitive. Handlers must
still validate semantics, post-decode invariants and authority. Schema validity
is not permission to execute. Successful values are JSON-encoded (64 KiB maximum);
errors are generic in model-facing results, except explicit short ToolFailure messages.
Tool authors must not include secrets or raw filesystem/remote errors in these messages.
Return no secrets as tool output.

Tools run sequentially. The default limits are eight model calls and 32 tool
calls per run. A response exceeding the remaining budget is refused before
starting that batch; tools are not started on the last allowed model call.
No automatic retry is performed. A failed tool can have already changed
external state.

OnEvent is synchronous. Returning an error stops execution; an observer may
receive a tool completion after a tool has caused an effect. Cancellation
depends on the supplied model, callback and handlers honoring the context.
There are no runtime-owned background goroutines. Concurrent runs are supported
only with concurrency-safe models and tool implementations.

Optional provider adapters implement Model. Result.Usage records only token
counts reported by a successful model response, associated with its step.
Optional [workspace tools](workspace.md) provide a bounded file-access API.
An optional FinalVerifier runs once after a valid final assistant response,
including text-only turns. It is not invoked after an earlier run failure.
A valid report is copied into Result.Verification. Non-passing, unavailable
or malformed evidence produces a distinct run error; final text and prior
effects remain diagnostic evidence, not a successful result. The verifier
must honor cancellation. No retry, rollback or automatic corrective model
turn occurs. Verification may itself have effects and does not prove the
workspace is immutable. See [verification](verification.md).
No OS sandbox, general permission system or persistent state is included. Only register operations that the caller authorizes.
