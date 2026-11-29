# Explicit MCP tool bindings

The optional `mcp` package uses the official MCP Go SDK over an already-open
caller-supplied duplex stream or an explicit Streamable HTTP endpoint. It does not discover endpoints, credentials,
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
resource isolation or remote execution sandbox is provided. Lossless structured results are a future slice.
Native Linux tests use synthetic local peers; no live server has been tested.

## Streamable HTTP

Use the same reviewed Config with an explicitly trusted endpoint:

```go
client, err := mcp.ConnectHTTP(ctx, mcp.HTTPConfig{
    Endpoint: "https://mcp.example.com/mcp",
    BearerToken: token, // optional, supplied by the caller
}, cfg)
```

For HTTP, the pinned SDK requires a stateless server for protocol 2026-07-28.
A negotiated fallback to an older version is rejected.

HTTPS uses verified TLS (system roots, or an explicitly supplied copied
RootCAs pool). Unauthenticated literal loopback HTTP is also supported.
URL credentials, query strings and fragments are rejected. No environment
proxy, redirect following, automatic OAuth, reconnect or standalone GET
stream is enabled. The caller chooses the trusted endpoint; this is not
a network sandbox or SSRF filter.

Only finite request/response JSON or SSE bodies are supported: each entire
response, including error bodies and trailing SSE bytes, is buffered up to
1 MiB before decoding. An oversized body is rejected. Compressed bodies
are not supported. Requests must finish within configured deadlines and
HTTP transport timeouts; this subset does not deliver live progress or
support indefinitely open or interactive streams. A canceled or failed
call may already have produced remote effects. No automatic tool replay.

## Separate discovery catalog

Discovery is an explicit, one-shot metadata review operation. It opens and
closes its own connection, not the executable Client:

```go
catalog, err := mcp.DiscoverHTTP(ctx, mcp.HTTPConfig{
    Endpoint: "https://mcp.example.com/mcp",
    BearerToken: token,
}, mcp.DiscoveryConfig{
    ProtocolVersion: "2026-07-28",
    MaxPages: 4, MaxTools: 64,
})
// Check err and catalog.Complete; display names/descriptions as untrusted data.
```

DiscoverIO accepts an already-open independent duplex stream with the same
ownership policy as ConnectIO. Neither API returns an executable client,
remote schemas, annotations, opaque cursors or bindings. The SDK may round
numbers in decoded schemas and cache tool definitions that affect HTTP
headers; separating discovery from execution avoids importing those cached
definitions into the execution connection. Construct reviewed bindings with
independently verified exact local schemas, not the returned catalog.
Modern HTTP tools that require server-annotated Mcp-Param-* headers for
supplied arguments are not supported by these execution bindings; strict
servers can reject such calls. The adapter does not infer header authority
from discovery.

Default bounds: 15 seconds total cooperative connect/list timeout, four
pages, 64 tools. Maximums: two minutes, eight pages, 128 tools; 1 KiB
continuation, 2 KiB per description, 32 KiB aggregate name/description bytes.
A page/tool budget stop returns Complete=false; no continuation token is
exposed. Repeated or invalid cursors, duplicate/invalid names, invalid
metadata, cancellation and remote errors fail without returning a partial
catalog. Complete means pagination ended within bounds on SDK-visible
tools, not proof of an exhaustive or stable server inventory: the SDK may
filter invalid definitions. Descriptions are untrusted display data, never
model instructions or authorization. SDK teardown may take additional time.
