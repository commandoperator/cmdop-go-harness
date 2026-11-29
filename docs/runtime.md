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
than silently retried. This prototype has no durable store or automatic
side-effect recovery.

Tools are caller-owned operations. Arguments must be a JSON object with a
maximum encoded size of 64 KiB. Struct decoding rejects unknown fields and
type mismatches. Duplicate JSON object members, excess nesting and missing top-level required
members are rejected. The schema is not yet fully enforced: handlers must
validate remaining constraints, semantics and authority. Successful values are JSON-encoded (64 KiB maximum);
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
No OS sandbox, general permission system or persistent state is included. Only register operations that the caller authorizes.
