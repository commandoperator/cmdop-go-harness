# CMDOP Go Harness

![CMDOP Go Harness: build your own AI agents with an embeddable runtime for Go.](assets/go-harness-showcase-v1.webp)

An embeddable AI agent runtime for Go. Bring your own model and tools.

**v0.2.0 — renamed repository and Go module path.** MIT-licensed; APIs may change before v1.0.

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

## Install

Requires Go 1.26.

```sh
go get github.com/commandoperator/cmdop-go-harness@v0.2.0
```

See the [release notes](CHANGELOG.md), [MIT license](LICENSE), and
[third-party notices](THIRD_PARTY_NOTICES.md).

## Try the offline example

```sh
git clone --branch v0.2.0 https://github.com/commandoperator/cmdop-go-harness.git
cd cmdop-go-harness
go run ./examples/basic
```

Expected output:

```text
Tool result: 5
```

Read the [runtime contracts](docs/runtime.md), [OpenAI-compatible guide](docs/providers/openai.md) and [Anthropic guide](docs/providers/anthropic.md), and [Responses guide](docs/providers/responses.md), and [Gemini guide](docs/providers/gemini.md).
See [workspace tools](docs/workspace.md) for explicit file access and limitations, [verification](docs/verification.md) for caller-approved checks, and [local conversation archive](docs/conversations.md) for explicit history storage.
Provider adapters have local HTTP integration tests; live interoperability with individual model services has not yet been verified.

## Embedding

See the [embedding guide](docs/embedding.md) for a complete offline consumer example using the agent, workspace tools and local session archive.

## Platform verification

Native regression, race, and offline consumer tests use Linux amd64.
CGO-free compilation is checked for Linux, macOS, and Windows on amd64
and arm64. Cross-compilation does not establish native runtime behavior.

## Architecture and contributing

See the [package architecture](docs/architecture.md) and [contribution guide](CONTRIBUTING.md). The root API is independent of optional adapters.

## Development

```sh
go test ./...
go vet ./...
go test -race ./...
```

More providers and lossless MCP structured results are planned. This library does not require a CMDOP account or server.

Related project: [CMDOP](https://cmdop.ai).
