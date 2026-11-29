# CMDOP Go Agent

An embeddable AI agent runtime for Go. Bring your own model and tools.

**Development preview.** The API is not stable yet. No tagged release or open-source license has been published.

## What works

- In-process agent loop with a provider-neutral model interface
- Typed custom tools, bounded execution and conversation history
- Streaming text, cancellation and per-step reported token usage
- Optional OpenAI-compatible Chat Completions and native Anthropic Messages adapters
- Standard-library-only implementation

## Try the offline example

Requires Go 1.26.

```sh
git clone https://github.com/commandoperator/cmdop-go-agent.git
cd cmdop-go-agent
go run ./examples/basic
```

Expected output:

```text
Tool result: 5
```

Read the [runtime contracts](docs/runtime.md), [OpenAI-compatible guide](docs/providers/openai.md) and [Anthropic guide](docs/providers/anthropic.md).
Provider adapters have local HTTP integration tests; live interoperability with individual model services has not yet been verified.

## Development

```sh
go test ./...
go vet ./...
go test -race ./...
```

Durable sessions, workspace tools, more providers and MCP integrations are planned. This library does not require a CMDOP account or server.

Related project: [CMDOP](https://cmdop.ai).
