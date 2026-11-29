# Explicit MCP tool bindings

The optional `mcp` package uses the official MCP Go SDK over an already-open
caller-supplied duplex stream. It does not discover endpoints, credentials,
or launch a server. The caller owns the choice and trust of the peer and
supplies reviewed local tool descriptions and schemas.

```go
client, err := mcp.ConnectIO(ctx, stream, mcp.Config{
    ProtocolVersion: "2026-07-28",
    Bindings: []mcp.Binding{
        {
            RemoteName: "search",
            Spec: agent.ToolSpec{
                Name: "approved_search",
                Description: "Search the caller-approved source",
                InputSchema: json.RawMessage(
                    `{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`,
                ),
            },
        },
    },
})
if err != nil {
    return err
}
defer client.Close()
a, err := agent.New(agent.Config{Model: model, Tools: client.Tools()})
// Check err; run the agent only while the connection is open.
```

The stream implements io.ReadWriteCloser and carries the SDK's newline-
delimited JSON-RPC protocol. Closing it must unblock reads and writes.
Configuration errors leave ownership with the caller. After a connection
attempt begins, the adapter owns the stream including on failure. Close
after all runs finish. Connect and call timeouts are cooperative, not hard
deadlines for arbitrary I/O. Supported versions are 2025-11-25 and
2026-07-28, explicitly selected; a different negotiated version is rejected.

Up to 32 reviewed bindings are compiled using the existing local JSON Schema
validator before connecting. The local tool name is an alias for a fixed
remote name. No automatic tool discovery or server-provided annotations,
instructions, or descriptions determine which tools are registered. Roots,
sampling and elicitation handlers are not enabled; automatic multi-round-
trip input handling is disabled. The adapter sends exact raw JSON arguments.
It has no automatic retries of tool calls. Cancellation or failure does not
prove that a remote effect did not occur.

Only text results are supported in this slice. Text blocks are returned in
order as `{"text":["first","second"]}`. StructuredContent, media, resources
and requests for additional input are rejected rather than silently dropped.
Remote errors are redacted by the agent's usual tool failure handling.
No remote metadata is included in the model-facing result. Successful
remote text may still be untrusted or sensitive: the caller explicitly
authorizes sharing it with the selected model.

Inbound SDK frames are capped at 1 MiB; at most 64 text blocks and 32 KiB
of text are accepted, also subject to the runtime's 64 KiB encoded result
limit. SDK connection I/O may have its own internal lifecycle; no hard
resource isolation or remote execution sandbox is provided. HTTP transport,
remote discovery review and structured results are future slices.
Native Linux tests use synthetic local peers; no live server has been tested.
