# Local conversation archive

The optional `session` package stores caller-owned completed conversations
in a local SQLite database. It is separate from model execution. No model,
tool, or background process is started by opening or reading the archive.

```go
archive, err := session.Open(ctx, absoluteDatabasePath, session.Config{
    Context: "my-application",
})
if err != nil {
    return err
}
defer archive.Close()

result, runErr := a.Run(ctx, agent.Request{Prompt: "Hello"})
revision, err := archive.SaveCompleted(ctx, "conversation-1", "", result, runErr)
// Handle err; a nonempty revision identifies the saved version.
```

Pass the actual error returned by Run. SaveCompleted refuses failed runs,
including failed final verification, and incomplete or invalid histories.
The caller is trusted; syntactically valid history alone does not prove an
operation succeeded. No automatic persistence or interrupted-operation
recovery is enabled.

```go
record, err := archive.Load(ctx, "conversation-1")
// Check err. To continue a completed conversation, explicitly use
// record.Messages as Request.History with the same trusted model context.
```

An empty expected revision creates a new record. To replace or delete,
supply the current revision. A stale or missing expected version produces
ErrConflict. If a write was interrupted or returns an error, read the
record before deciding whether to retry; do not assume no commit occurred.
List returns bounded pages of identifiers and revisions; pass the returned
Next as the next after parameter. Each page is an observation, not a frozen
snapshot across calls. Delete is logical deletion, not secure erasure.

## Ownership and limits

Use a dedicated local database file in an existing trusted directory. Open
requires an absolute path, creates a missing file with restrictive initial
permissions, and rejects observed nonregular files, unrelated nonempty
databases and incompatible schema/context. The caller serializes initial
opening and schema upgrades. Concurrent opened handles can conditionally
update records; a busy database returns ErrBusy. SQLite and the filesystem
determine actual durability. The library is not a filesystem sandbox,
encrypted store, process-recovery manager or backup system.

Each archive is bound to the explicit non-secret Context label. Native
assistant attachments are rejected unless NativeFormat is explicitly set
to the matching model format. Preserve the original provider/account/model
context and do not forward native data to another model or provider.
The label is an application convention, not access control. Treat all
stored history, tool results and native data as sensitive. A caller is
responsible for filesystem access, retention, backups and deletion.
The archive preserves native bytes and argument strings, checks record
integrity and validates history before returning it. This detects some
corruption, not malicious tampering. The adapter still validates its own
native payload before network use.

Records are limited to 16 MiB of encoded data, 2048 messages, 4096
historical tool calls, and the runtime's native-history limits. There is no
automatic compaction or retrieval index yet. Only completed conversations
are accepted; pending tools are never dispatched from stored history.

SQLite uses the optional ncruces Go driver and Goose migrations. Importing
the package also registers the driver's default sqlite3 name; if another
driver registers that name, configure the upstream driver name at build
time or avoid combining conflicting driver imports. Native macOS/Windows,
power-loss durability and hostile database inputs have not been verified.

Run the offline example: `go run ./examples/archive`.
