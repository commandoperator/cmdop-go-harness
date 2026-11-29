# Third-party notices

CMDOP Go Harness's own source is licensed under [MIT](LICENSE). Third-party
dependencies are not relicensed by that grant. This repository is distributed
as a Go source module; it does not vendor dependencies or ship prebuilt
executables in v0.1.0.

The table inventories the external modules imported by this version's
packages and examples, including the Linux test import graph and CGO-free
builds for Linux, macOS and Windows on amd64 and arm64. License families are
summaries of the corresponding upstream license files, not replacement
license texts. For the complete selected module graph, consult
`go list -m all` and `go.mod` / `go.sum`. Consult the original
LICENSE, COPYING, NOTICE and per-file notices at each pinned module version.
Additional dependencies in the selected graph may be used by other packages
or configurations.

| Module | Version | Upstream license summary |
| --- | --- | --- |
| `cloud.google.com/go` | `v0.116.0` | Apache-2.0 |
| `cloud.google.com/go/auth` | `v0.18.2` | Apache-2.0 |
| `cloud.google.com/go/compute/metadata` | `v0.9.0` | Apache-2.0 |
| `github.com/anthropics/anthropic-sdk-go/v2` | `v2.15.0` | Apache-2.0; MIT-style |
| `github.com/bahlo/generic-list-go` | `v0.2.0` | BSD-style |
| `github.com/bmatcuk/doublestar/v4` | `v4.10.4` | MIT-style |
| `github.com/buger/jsonparser` | `v1.1.2` | MIT-style |
| `github.com/cespare/xxhash/v2` | `v2.3.0` | MIT-style |
| `github.com/coder/websocket` | `v1.8.15` | ISC-style |
| `github.com/dlclark/regexp2/v2` | `v2.5.1` | MIT-style |
| `github.com/felixge/httpsnoop` | `v1.1.0` | MIT-style |
| `github.com/go-logr/logr` | `v1.4.4` | Apache-2.0 |
| `github.com/go-logr/stdr` | `v1.2.2` | Apache-2.0 |
| `github.com/google/go-cmp` | `v0.7.0` | BSD-style |
| `github.com/google/jsonschema-go` | `v0.4.3` | MIT-style |
| `github.com/google/s2a-go` | `v0.1.9` | Apache-2.0 |
| `github.com/googleapis/enterprise-certificate-proxy` | `v0.3.11` | Apache-2.0 |
| `github.com/googleapis/gax-go/v2` | `v2.17.0` | BSD-style |
| `github.com/gorilla/websocket` | `v1.5.4-0.20240701034025-d67f41855da4` | BSD-style |
| `github.com/invopop/jsonschema` | `v0.14.0` | MIT-style |
| `github.com/mfridman/interpolate` | `v0.2.0` | MIT-style |
| `github.com/modelcontextprotocol/go-sdk` | `v1.8.0` | Apache-2.0 / MIT (code); CC BY 4.0 (documentation) |
| `github.com/ncruces/go-sqlite3` | `v0.38.1` | MIT-style |
| `github.com/ncruces/go-sqlite3-wasm/v6` | `v6.7.35401` | MIT-0; upstream translated code retains original licenses |
| `github.com/ncruces/julianday` | `v1.0.0` | MIT-style |
| `github.com/openai/openai-go/v3` | `v3.108.0` | Apache-2.0 |
| `github.com/pb33f/ordered-map/v2` | `v2.3.1` | Apache-2.0 |
| `github.com/pressly/goose/v3` | `v3.30.2` | MIT-style |
| `github.com/santhosh-tekuri/jsonschema/v6` | `v6.0.3` | Apache-2.0 |
| `github.com/segmentio/asm` | `v1.2.1` | MIT-style |
| `github.com/segmentio/encoding` | `v0.5.4` | MIT-style |
| `github.com/standard-webhooks/standard-webhooks/libraries` | `v0.0.1` | MIT-style |
| `github.com/tidwall/gjson` | `v1.20.1` | MIT-style |
| `github.com/tidwall/match` | `v1.1.1` | MIT-style |
| `github.com/tidwall/pretty` | `v1.2.1` | MIT-style |
| `github.com/tidwall/sjson` | `v1.2.5` | MIT-style |
| `github.com/tiktoken-go/tokenizer` | `v0.10.0` | MIT-style |
| `github.com/yosida95/uritemplate/v3` | `v3.0.2` | BSD-style |
| `go.opentelemetry.io/auto/sdk` | `v1.2.1` | Apache-2.0 |
| `go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp` | `v0.72.0` | Apache-2.0; BSD-style |
| `go.opentelemetry.io/otel` | `v1.47.0` | Apache-2.0; BSD-style |
| `go.opentelemetry.io/otel/log` | `v1.47.0` | Apache-2.0; BSD-style |
| `go.opentelemetry.io/otel/metric` | `v1.47.0` | Apache-2.0; BSD-style |
| `go.opentelemetry.io/otel/trace` | `v1.47.0` | Apache-2.0; BSD-style |
| `go.uber.org/multierr` | `v1.11.0` | MIT-style |
| `go.yaml.in/yaml/v4` | `v4.0.0-rc.2` | Apache-2.0; MIT-style |
| `golang.org/x/crypto` | `v0.59.0` | BSD-style |
| `golang.org/x/net` | `v0.62.0` | BSD-style |
| `golang.org/x/oauth2` | `v0.36.0` | BSD-style |
| `golang.org/x/sync` | `v0.25.0` | BSD-style |
| `golang.org/x/sys` | `v0.50.0` | BSD-style |
| `golang.org/x/text` | `v0.44.0` | BSD-style |
| `golang.org/x/time` | `v0.15.0` | BSD-style |
| `google.golang.org/genai` | `v1.79.1` | Apache-2.0; BSD-style |
| `google.golang.org/genproto/googleapis/rpc` | `v0.0.0-20261110000943-09e21b237f2c` | Apache-2.0 |
| `google.golang.org/grpc` | `v1.85.0` | Apache-2.0 |
| `google.golang.org/protobuf` | `v1.36.12` | BSD-style |

## Embedded and generated dependency material

- `github.com/ncruces/go-sqlite3-wasm/v6` contains generated translations
  and embedded SQLite/FTS5 data. The module's MIT-0 grant does not replace
  the original authors' licenses in translated material. See the
  [upstream repository](https://github.com/ncruces/go-sqlite3-wasm)
  and [SQLite copyright information](https://www.sqlite.org/copyright.html).
- `github.com/tiktoken-go/tokenizer` generates vocabulary maps using
  OpenAI's public encoding data. See its
  [upstream repository](https://github.com/tiktoken-go/tokenizer)
  and [OpenAI tiktoken](https://github.com/openai/tiktoken). Preserve
  applicable upstream notices and data attribution.
- `github.com/santhosh-tekuri/jsonschema/v6` embeds JSON Schema
  metaschemas. Consult the module's license and the
  [JSON Schema project](https://json-schema.org/) for applicable notices.
- `google.golang.org/protobuf` embeds generated editions defaults.
  Its upstream license and notices continue to apply.

The Go module's source archive contains its own SQL migration, not copies
of these external dependency assets. When redistributing a binary, vendored
source, or another bundle containing dependencies, determine the packages
and assets actually included, preserve the required copyright and license
texts, and include applicable notices. This source inventory alone is not
a complete notice bundle for an arbitrary downstream executable.
