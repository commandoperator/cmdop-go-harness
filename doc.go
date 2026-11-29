// Package agent provides an embeddable model-and-tool runtime for Go.
//
// The root package owns the provider-neutral contracts and synchronous run
// lifecycle. New constructs an agent from an explicitly supplied Model and
// caller-approved Tools; Run executes one bounded turn. NewTool binds a
// typed Go handler to a reviewed JSON Schema.
//
// Optional provider adapters, conversation archives, workspace tools, MCP,
// skills and delegation live in separate packages. The root runtime does not
// load them automatically or discover credentials, start background work,
// or grant access to local or remote resources.
package agent
