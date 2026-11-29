# Embedding CMDOP Go Harness

The library is designed to run inside the application that owns the model,
tools, workspace and conversation archive. Construction does not start a
service, discover credentials, or grant filesystem access. Register only
the capabilities the caller has chosen to expose.

## Compose a local agent

The following sequence is exercised by the automated external-consumer
contract test at `internal/consumertest/testdata/consumer/main.go`:

1. Create a caller-owned workspace directory and open it explicitly.
2. Ask the workspace for its tools and pass those tools to `agent.New`.
3. Supply an implementation of `agent.Model` and call `Run`.
4. Persist the completed result explicitly through `session.Archive`.
5. Close and reopen the archive, then load the same conversation.

The fixture uses a deterministic in-process model. It creates a file only
inside an OS-generated temporary directory and deletes that directory when
it exits. It does not call a real model provider or access user files.

Run the consumer contract locally with:

```sh
go test ./internal/consumertest
```

The test creates a separate temporary Go module, imports only public
packages, resolves the local checkout via a module replacement, and runs
with module/network lookup disabled. This verifies the shape of a real
consumer build without publishing a new version.

## Ownership and lifecycle

The embedding application owns:

- Model configuration, endpoint selection, credentials and cancellation.
- Which tools are registered and what authority their handlers have.
- The root directory and access mode passed to `workspace.Open`.
- Archive path, context identity, retention and revision handling.
- Logging, application shutdown and any policy around retry or side effects.

The runtime is synchronous and caller-driven. It does not persist history
automatically, run work in the background, sandbox tool handlers, or
guarantee rollback of external side effects. See the [runtime contracts](runtime.md),
[workspace limits](workspace.md), and [archive behavior](conversations.md).
