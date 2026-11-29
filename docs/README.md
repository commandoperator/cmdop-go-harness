# CMDOP Go Harness documentation

v0.2.0: an early MIT-licensed Go-native agent harness with explicit execution, context, tools and verification contracts.
See the [changelog](../CHANGELOG.md) and [license](../LICENSE).

- [Quickstart](../examples/basic/main.go): offline typed-tool example.
- [Package architecture](architecture.md): dependency boundaries and source layout.
- [Runtime contracts](runtime.md): model, tools, history, cancellation and limits.
- [OpenAI-compatible adapter](providers/openai.md): streaming setup and supported subset.
- [OpenAI Responses adapter](providers/responses.md): stateless text and client functions.
- [Anthropic Messages adapter](providers/anthropic.md): native streaming and client tools.
- [Gemini Developer API](providers/gemini.md): text, direct functions and native signatures.
- [Workspace tools](workspace.md): opt-in bounded text-file access.
- [Verification](verification.md): explicit checks and optional final gate.
- [Local conversation archive](conversations.md): optional SQLite history storage and full-text search.

- [MCP tool bindings](mcp.md): caller-reviewed tools over duplex streams and HTTP; isolated discovery.

- [Local skills](skills.md): bounded metadata catalog and explicit activation.
- [Child-agent delegation](subagents.md): independent child turns and explicit budgets.

Local context budgeting is described in [runtime contracts](runtime.md#context-budgeting).
Additional provider adapters and lossless MCP structured results are future work. Guides follow working examples.
- [Embedding guide](embedding.md): compose public runtime, workspace and archive packages in an external application.
