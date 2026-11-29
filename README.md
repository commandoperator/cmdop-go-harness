# CMDOP Go Agent

An embeddable AI agent runtime for Go. Bring your own model and tools.

**Development preview.** The API is not stable yet. No tagged release or open-source license has been published.

## What works

- In-process agent loop with a provider-neutral model interface
- Typed custom tools, bounded execution and conversation history
- Streaming text, cancellation and per-step reported token usage
- Optional OpenAI-compatible Chat Completions, OpenAI Responses (stateless text/function and experimental native-history subset), and native Anthropic Messages and Gemini Developer API adapters
- Optional bounded workspace discovery, text search and file tools with content revisions
- JSON Schema validation for typed tool inputs
- Optional named verification suite and final success gate
- Optional local SQLite archive of completed conversations with opt-in full-text search
- Optional reviewed MCP tool bindings over caller-owned streams or bounded Streamable HTTP, plus a separate metadata-only discovery catalog
- Optional offline text token counting and complete-turn context selection
- Optional bounded local SKILL.md catalog and explicit revision-matched activation
- Optional synchronous child-agent delegation with separate tools and reservation budgets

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

Read the [runtime contracts](docs/runtime.md), [OpenAI-compatible guide](docs/providers/openai.md) and [Anthropic guide](docs/providers/anthropic.md), and [Responses guide](docs/providers/responses.md), and [Gemini guide](docs/providers/gemini.md).
See [workspace tools](docs/workspace.md) for explicit file access and limitations, [verification](docs/verification.md) for caller-approved checks, and [local conversation archive](docs/conversations.md) for explicit history storage.
Provider adapters have local HTTP integration tests; live interoperability with individual model services has not yet been verified.

## Development

```sh
go test ./...
go vet ./...
go test -race ./...
```

More providers and lossless MCP structured results are planned. This library does not require a CMDOP account or server.

Related project: [CMDOP](https://cmdop.ai).
