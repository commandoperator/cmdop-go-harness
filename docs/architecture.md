# Package architecture

CMDOP Go Harness is a single Go module, not an application server.
The module root is the actual public `agent` package; keep the existing
import path and Go type identities. Optional capabilities are imported
explicitly. Private implementation packages are not public APIs.

## Layout

```text
.
├── agent.go                   # Agent, run lifecycle, request/result
├── model.go                   # Model boundary and usage contracts
├── conversation.go            # Messages, native attachments, history
├── tool.go                    # Public typed tool registration
├── verification.go            # Verification contracts
├── doc.go                     # Package documentation
├── internal/
│   ├── toolcall/              # Schema, JSON limits, typed invocation
│   ├── nativepayload/         # Opaque native data policy
│   ├── providerio/            # Shared bounded SDK I/O
│   └── archtest/              # Import boundary regression tests
├── providers/
│   ├── anthropic/
│   ├── gemini/
│   └── openai/
├── context/                   # Context budgeting
├── session/                   # Local conversation persistence
│   └── internal/
│       ├── recordcodec/       # Versioned record encoding
│       └── sqlitefile/        # SQLite file and connection policy
├── workspace/                 # Explicit file capabilities
│   └── internal/
│       ├── pathpolicy/        # Portable paths and bounded globs
│       └── textedit/          # Text revisions and exact edits
├── mcp/                       # Explicit MCP integration
├── skills/                    # Reviewed local skills
├── subagents/                 # Bounded synchronous delegation
├── tools/
│   └── verify/                # Optional checks
├── examples/                  # Runnable consumer examples
├── docs/                      # Public usage and architecture
├── assets/                    # Public documentation artwork
└── .github/                   # Contribution and CI metadata
```

Unit tests stay alongside the package they exercise. Root tests check
public orchestration and integration contracts, including tool authority.
There is no top-level grab-bag utility package, duplicated API facade,
or separate module for each optional capability.

## Dependency direction

```text
examples -> public packages
providers -> agent + internal/providerio
context, session, workspace, mcp, subagents, tools/verify -> agent
skills -> workspace
agent -> internal/toolcall + internal/nativepayload
session -> session/internal/recordcodec + session/internal/sqlitefile
session/internal/recordcodec -> agent
workspace -> workspace/internal/pathpolicy + workspace/internal/textedit
private root helpers -> stdlib / approved external libraries
```

The root must not import optional capability packages or third-party SDKs
directly. Third-party production imports are explicitly allowlisted per
package in `internal/archtest`; adding a package or external import
requires an intentional policy update and review. Root-private helpers must not import the root or optional public packages.
Domain-private helpers may depend on the root contracts only through an
explicitly reviewed edge; they must not depend on their owning public
package. Go internal import rules also restrict domain-private helpers to their
owning subtree. Provider-specific request/response interpretation stays
in its owning adapter. A new cross-package edge or production package
requires updating the explicit architecture test and reviewing its
authority and dependency implications.

Run `go test ./internal/archtest` to check these rules. The test scans
production Go import declarations (including platform-specific files);
it is a package-boundary check, not an OS security boundary or a complete
analysis of dependencies' internal behavior.

## Evolution

Preserve published import paths and exported contracts unless a deliberate
versioned migration is approved. Introduce a private package when it has
a cohesive implementation responsibility, not simply because a file is
long. Add public packages only for a distinct consumer-facing capability.
Keep examples and docs aligned with actual tested behavior. See
[contributing](../CONTRIBUTING.md) and [runtime contracts](runtime.md).

## Provider protocol boundaries

Each adapter owns its wire types, request projection, stream completion
and native replay semantics. OpenAI Responses separates raw wire records,
progress validation and SSE consumption; Gemini separates part projection,
native history and request assembly. Anthropic retains its existing client,
wire and stream separation. Shared transport policy stays in providerio.
