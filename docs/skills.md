# Local skills

The optional skills package supports a strict local subset of the
[Agent Skills format](https://agentskills.io/specification): YAML frontmatter
and Markdown in SKILL.md. The caller explicitly selects a trusted root.
There is no automatic search of home directories or installed applications.

```go
catalog, err := skills.Load(ctx, directory, skills.Config{})
if err != nil {
    return err
}
for _, info := range catalog.List() {
    // Display only untrusted name, description and content revision.
    _ = info
}
doc, err := catalog.Inspect("report-skill")
if err != nil {
    return err
}
// Review the actual document and decide whether to trust its instructions.
// Only after that explicit application/caller decision:
active, err := catalog.Activate(doc.Info.Name, doc.Info.Revision)
if err != nil {
    return err
}
// For a new conversation, the caller can choose to add the reviewed body.
req := agent.Request{
    Prompt: "Prepare a report from the provided data.",
    History: []agent.Message{
        {Role: agent.RoleSystem, Text: active.Body},
    },
}
```

The catalog contains immutable snapshots; List does not expose bodies.
Inspect returns a copy, including optional metadata. Activate checks the
digest of the complete original SKILL.md and returns the stored body.
The digest establishes identity, not trust or permission. Existing catalogs
do not observe later filesystem changes; load a new catalog to review
updated documents. No automatic role promotion, model invocation or
tool registration occurs. The application controls its agent configuration
and should not place untrusted skill text in privileged instructions.

Load reads fixed SKILL.md files in valid-name direct child directories
using the read-only rooted workspace API. Missing files, non-candidate
names and observed directory symlinks are skipped. Invalid candidate
documents, unreadable visible entries or bounds failures return an error
without a partial catalog. This is not a transactional filesystem view
or OS sandbox; external writers, mounts and hard links are not isolated.
Only use a dedicated caller-selected skills directory.

Defaults: 64 skills and 64 KiB per file; ceilings: 128 skills, 128 KiB
per file, 1 MiB aggregate accepted raw document bytes, 16 KiB YAML
frontmatter, 200 visible root list entries (additional workspace scan
and output bounds apply). Cancellation is cooperative. Parse can
also review caller-provided document text without a filesystem.

Names use ASCII lowercase letters/digits and single separating hyphens,
1–64 characters, matching the directory. Description is nonempty and
at most 1024 Unicode characters. Optional license (512 characters),
compatibility (1–500), metadata (up to 32 string pairs, bounded keys and
values), and allowed-tools (2048 characters) are validated but inert.
This subset rejects unknown fields, aliases/anchors, duplicate keys,
non-string metadata values, custom tags, unsupported control characters,
and ambiguous/coercive YAML. LF and CRLF are accepted; the body is
preserved, not rendered, templated or interpreted.

Scripts, references, assets, remote installation, tool permission
expressions and automatic activation are not supported. The package never
loads other skill files or executes embedded commands. This is a library
development preview, not a complete Agent Skills conformance claim.
