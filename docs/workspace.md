# Workspace tools

The optional workspace package supplies bounded UTF-8 text-file operations.
Open an existing caller-selected directory, register the returned tools, and
close the workspace when the application no longer needs it.

```go
w, err := workspace.Open(projectDir, workspace.Config{Writable: true})
if err != nil {
    return err
}
defer w.Close()

tools, err := w.Tools()
if err != nil {
    return err
}
a, err := agent.New(agent.Config{Model: model, Tools: tools})
// Check err before running a.
```

Omit Writable for read-only access; no workspace tools are automatically
registered by the core. Choose a dedicated trusted workspace containing only
files the model is authorized to see or change.

| Tool | Behavior |
| --- | --- |
| read_file | Complete bounded read and content revision |
| create_file | Create a new file; never clobber an existing entry |
| replace_file | Replace a file only when its content revision matches |
| edit_file | Replace one unique exact fragment, with matching indentation and line endings |

Paths use slash-separated relative names, not absolute paths or home expansion.
Parent directories must exist. Observed symlinks and nonregular files are
refused; the rooted filesystem boundary also rejects escaping traversal.
Common credential-related names and temporary-file names are excluded, but
this is not a secret scanner. The default file limit is 48 KiB, configurable
up to 1 MiB for direct operations. Model-facing reads are additionally limited
to 60 KiB of encoded JSON; the core's tool-argument and result cap is 64 KiB.
An oversized or invalid read returns no partial content or revision.
Files must contain valid UTF-8 without NUL bytes. Exact edits do not
normalize whitespace; mixed or CR-only line endings are refused.

Content revisions identify bytes, not permissions or proof that a model read a
file. One workspace handle serializes cooperating operations. A replacement
checks the current bytes immediately before publication, but this is not an
atomic compare-and-swap against independent external writers. New files are
published without clobbering an existing path, using filesystem hard-link
support; unsupported operations fail rather than silently weaken the contract.
Successful publication may report cleanup_pending if temporary entry cleanup
fails. A cancellation after publication does not undo the effect.
File mode bits are preserved for replacement where supported, not ownership,
ACLs or extended attributes. There is no crash-durability guarantee.

The workspace is not an OS sandbox. It does not isolate mounts, preexisting
hard links, hostile concurrent filesystem writers, or untrusted code. Do not
use an adversarial or concurrently modified filesystem as the isolation
boundary. Use a separately isolated environment for hostile input or project
execution. Do not register unrestricted process tools by default. Native
macOS/Windows acceptance is pending.

Run the offline example: `go run ./examples/workspace`.

Directory listing, search, multi-edit, other encodings, execution backends
and automatic verification are not part of this slice.
