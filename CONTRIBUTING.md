# Contributing

CMDOP Go Harness is an embeddable, provider-neutral Go library. Read the
[package architecture](docs/architecture.md) and relevant package guide
before proposing a change.

## Development

Use Go 1.26 or newer, a feature branch, and a small, reviewable change.
Keep tests with their packages and use synthetic fixtures for model and
MCP tests. Do not require real credentials, private repositories, or paid
model calls for the default test suite.

```sh
gofmt -w path/to/changed.go
go mod tidy -diff
go test ./...
go vet ./...
go test -race ./...
```

Run the architecture check with `go test ./internal/archtest`. New package
boundaries, external dependencies, public APIs and authority changes
need a clear rationale, tests, and updated documentation. Do not add
production dependencies solely for tests or duplicate existing libraries
without a reason.

## Pull requests and releases

Describe the problem, changed contracts, compatibility impact, and actual
checks run. Distinguish native runtime tests, cross-compilation, synthetic
fixtures and real service tests. Keep credentials, user data and internal
operational notes out of commits and issue reports.

Use immutable version tags: published versions are never moved. Bug fixes
or API changes go into a new version. README, examples, changelog and
license/third-party notices must reflect the released source. The lightweight
PR CI workflow is not a substitute for full release acceptance.

Contributions are subject to the repository's [MIT license](LICENSE).
Third-party material retains its own applicable licenses; record provenance.
