# Explicit child-agent delegation

The optional `subagents` package composes the existing agent runtime.
It is synchronous agent-as-tool delegation, not an automatic handoff,
distributed orchestrator or persistent worker service.

```go
scope, err := subagents.New(subagents.Config{
    Children: []subagents.Child{
        {
            Name: "reviewer",
            Description: "Review a supplied draft",
            Instructions: "Check the supplied draft for inconsistencies.",
            Config: agent.Config{
                Model: reviewerModel,
                // Only explicitly approved child tools, if any.
                MaxSteps: 4,
                MaxToolCalls: 8,
            },
        },
    },
    MaxRuns: 4,
    MaxTotalSteps: 16,
    MaxTotalToolCalls: 32,
})
if err != nil {
    return err
}
delegate, err := scope.Tool()
if err != nil {
    return err
}
parent, err := agent.New(agent.Config{
    Model: parentModel,
    Tools: []agent.Tool{delegate},
})
if err != nil {
    return err
}
result, err := parent.Run(ctx, agent.Request{Prompt: "Review the draft."})
// Check err and result. Use a fresh scope for a new parent turn.
```

The caller can instead use `scope.Run(ctx, "reviewer", task)` directly.
No implicit tools or delegation are installed in the core. Each invocation
creates an independent child conversation from its configured instructions
and submitted task. Parent tools, history, system instructions and native
provider state are not copied. The caller explicitly configures the child
model, tools and optional verifier; the parent model can choose only the
configured names and submit text, not change these capabilities.

The parent receives only successful final text, child name and counts of
model steps and tool attempts. Child transcript, intermediate events,
provider state, verifier evidence and raw errors are not returned.
Failures use generic error categories, with normal core tool-error
redaction. Child output is still untrusted data; the caller is responsible
for authorizing data sharing across configured models.

## Budget and lifetime

One scope is a non-resettable lifetime budget intended for one parent
turn. Defaults: 4 child starts, 16 reserved model steps, 32 reserved
tool attempts. Hard maxima: 16 starts, 256 steps, 512 tool attempts.
Child limits default to 4 steps and 8 tool attempts, max 16 and 32.
The complete configured maximum for a child is reserved before the
child starts and is never refunded, even if it finishes early or fails.
Invalid, busy and nested requests do not start or reserve a child.
Stats exposes coherent lifetime reservations and successful/failed counts.
These are conservative count limits, not token or financial accounting.

At most one child is active per scope; overlapping calls fail busy.
Nested delegation through this package is rejected even across scopes
when handlers propagate the supplied context. Each child has a
cooperative deadline (default 30 seconds, max two minutes), bounded by
the parent context. There are no background goroutines, implicit
retries, persistent sessions or rollback. A child can have already
caused effects before failure or cancellation.

Tasks and configured instructions are limited to 8 KiB each;
descriptions to 256 bytes; final text to 16 KiB and encoded result to
60 KiB. Up to 16 child definitions are supported. Child intermediate
history and provider behavior follow the existing runtime contracts.
No hard CPU, memory, token, cost or OS sandbox is provided.
Trusted caller-provided models, tools and verifiers must cooperate with
cancellation; they can have external effects or shared internal state.
No live interoperability or other-OS native acceptance is claimed.
