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
| list_files | List regular files and directories with optional recursive glob filtering |
| search_files | Literal or RE2 search of bounded text files, one match per line |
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

## Discovery and search

```go
listing, err := w.List(ctx, workspace.ListOptions{
    Path: "src", Glob: "**/*.go", Recursive: true, Limit: 100,
})
matches, err := w.Search(ctx, workspace.SearchOptions{
    Path: "src", Glob: "**/*.go", Query: "TODO", Limit: 50,
})
// Handle errors and inspect each result's Stats.
```

Both operations use the same rooted handle and exclusions as read_file.
Path defaults to the workspace root; glob is relative to that directory
(default **), with workspace-relative result paths. Listing is shallow unless
Recursive is true; search is always recursive. Glob matching uses Doublestar
v4 with slash separators, case-sensitive patterns, at most one whole-component
** and bounded wildcard complexity; brace alternatives and escapes are
not supported. No automatic .gitignore filtering. Search is case-sensitive
literal matching by default; Regex enables Go RE2 syntax, e.g. (?i)todo.
Only the first match per line is returned, with 1-based line/byte-column and
a UTF-8-safe excerpt of at most 512 bytes. LF/CRLF lines supported.
Search results are not file revisions; use read_file before editing.

Default result limit 100, maximum 200. Every call also caps enumeration at
4096 entries (plus one lookahead), relative recursion depth at 32, search
attempts at 256 files, and reserved read budget at 8 MiB. Each attempted
read reserves the configured per-file limit plus one byte, even if the file
is small. JSON results are bounded to 60 KiB; Truncated and StopReason
identify an exhausted budget. Stable trees are visited depth-first with
sorted siblings. If a directory exceeds the remaining enumeration budget,
its unsorted partial entries are omitted. Refine the selected directory
or glob; there is no pagination or full-project index.

Excluded paths, symlinks, nonregular files, unreadable paths, oversized
files and non-text files have separate skip counts. A non-truncated result
does not imply skipped content was searched. Cancellation is checked between
bounded filesystem operations and lines, not a hard deadline on OS I/O.
The caller chooses which tools to register; Tools now includes discovery
and search for read-only workspaces. The existing trusted-directory
requirement still applies. No subprocesses or external search service.

For explicitly configured project checks and a final success gate, see
[verification](verification.md). Multi-edit, other encodings and filesystem
sandboxing remain outside this package.

## Implementation boundaries

The public package owns rooted filesystem handles, authorization, locking,
read/write publication and discovery budgets. Domain-private path and text
policies perform validation and exact edit calculations without opening
files. The existing caller trust assumptions and operation limits remain
unchanged.
