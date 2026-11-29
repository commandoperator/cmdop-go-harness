# Changelog

## v0.1.0 — 2026-11-30

Initial MIT-licensed Go module release. Requires Go 1.26.

- Provider-neutral, embeddable model-and-tool runtime with bounded turns,
  typed tool validation, streaming, cancellation and usage reporting.
- Optional OpenAI-compatible Chat Completions, OpenAI Responses, Anthropic
  Messages and Gemini Developer API adapters.
- Bounded opt-in workspace tools, verification, local SQLite conversation
  archive and full-text search, and offline context selection.
- Explicit reviewed MCP bindings over caller-owned streams and bounded
  Streamable HTTP; isolated metadata discovery.
- Local SKILL.md catalog with explicit revision-matched activation.
- Synchronous, caller-configured child-agent delegation with separate
  contexts, approved tools and reservation budgets.

This is an early API. Live provider interoperability and native runtime
behavior outside Linux amd64 have not been verified. MCP structured
results requiring lossless numeric handling are not supported. See
[documentation](docs/README.md) and the individual package contracts
for the supported subsets and limitations. There is no OS sandbox,
automatic remote skill installation, or persistent distributed scheduler.

Source-only release. See [LICENSE](LICENSE) and
[third-party notices](THIRD_PARTY_NOTICES.md).
