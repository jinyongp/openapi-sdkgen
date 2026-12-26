# CLI reference

Use this page to look up command syntax and flag behavior. For a task-oriented
walkthrough, start with [Getting started](../guide/getting-started.md) or
[Generate and verify an SDK](../guide/generate.md).

## Help and version

```sh
openapi-sdkgen --help
openapi-sdkgen inspect --help
openapi-sdkgen generate --help
openapi-sdkgen compat --help
openapi-sdkgen --version
```

`generate --help` lists the targets, add-ons, and flags supported by the installed
CLI.

## `inspect` {#inspect}

```text
openapi-sdkgen inspect [options]
```

List APIs, filter their declarations, or export routes for selected generation.
See [Find APIs](../guide/inspect.md) for the workflow.

| Option | Meaning |
| --- | --- |
| `--input <source>` | JSON/YAML file, `file://` or HTTP(S) URL, or `-` for stdin |
| `--config <path>` | Reuse input and reference settings from an explicit generation TOML file |
| `--search <text>` | Case-insensitive substring in path, operation ID, or summary; repeatable |
| `--method <method>` | HTTP method; standard methods ignore case, custom methods match exact case; repeatable |
| `--tag <tag>` | Exact tag; repeatable |
| `--operation <operationId>` | Exact operation ID; repeatable |
| `--route <METHOD /path>` | Exact method and OpenAPI path template; repeatable |
| `--deprecated true\|false` | Deprecated status; an undeclared value matches false |
| `--format table\|json\|selection` | Table by default, versioned JSON, or a `[selection]` TOML fragment |
| `--target golang` | Analyze the full-document client for the selected target before filtering |
| `--with <addon>` | Add-on for explicit target analysis; documents with webhooks or callbacks need `server`; repeatable |
| `--schema-extension <path>` | Schema vocabulary manifest for explicit target analysis; repeatable |
| `--diagnostics-format human\|json` | Diagnostics on standard error |
| `--diagnostic-mode fail-fast\|collect` | Diagnostic collection mode |

`--input` is required unless the configuration supplies `source`. The
configuration's input and reference paths follow the same relative-path and
CLI override rules as generation. Its `selection`, `clients`, `target`, and
`output` are generation settings. Enable analysis with an explicit CLI target;
that analysis also reuses configured add-ons and schema extensions.

Repeated filter values match any value within that group. Different groups
must all match. Operation IDs and routes belong to one combined group.
Unknown exact IDs or routes fail; searches with no matches succeed in table
and JSON formats. Selection output requires a nonempty result.

Input authentication, TLS, stdin base, reference allowlist, lock, and offline
options are shared with [generation input options](#input-source-options).
The command preserves the configuration, reference lock, and SDK output;
reference caches follow the existing input policy.

### JSON result

| Field | Value |
| --- | --- |
| `schemaVersion` | `1` |
| `document` | `title`, document `version`, and `openapiVersion` |
| `total`, `matched` | API count before and after filters |
| `operations` | Rows sorted by path, then method |
| `documentsRead` | Decoded document count when measured by the lookup |
| `target`, `analysisScope` | Present for explicit analysis: selected `golang`, `full-document-client` |

Each row contains `method`, `path`, `route`, `operationId` (string or `null`),
`tags`, `summary`, `deprecated`, `source`, and its mounted JSON `pointer`.
Go rows add a `golang` object: `status` is `exposed`, `hidden`, or
`omitted`; `resourceCall` is a call expression or `null`; `routes` and
`operations` indicate public access through `Routes` and `Operations`.
`resourceOmission` gives the reason when a public API lacks a resource call. Call expressions use Go API names.

Standard output contains only the selected result format. Warnings and errors
go to standard error. Input, declaration, target analysis, and output errors
return a nonzero exit status. Use `generate --check` to verify SDK generation.

## `generate`

```text
openapi-sdkgen generate [options]
```

`--input` and `--target` are required unless they are supplied by `--config`.
Normal generation also requires `--output`; check mode makes `--output` optional.

### Core options

| Option | Meaning |
| --- | --- |
| `--config <path>` | Load repeated generation settings from one explicit TOML file; CLI flags override matching config values |
| `--input <source>` | OpenAPI 3.0.x, 3.1.x, or 3.2.x JSON/YAML source: local path, `file://` URL, HTTP(S) URL, or `-` for stdin |
| `--target golang` | Generate Go source |
| `--go-import-path <path>` | Override the Go import path inferred from the output module |
| `--go-package <name>` | Go root package name; default `api` |
| `--output <directory>` | Generated directory; with `--check`, verify an existing managed output |
| `--check` | Check whether SDK generation can succeed; with `--output`, also check that existing generated files are up to date. Existing files stay unchanged |
| `--incremental` | Update an existing manifest-owned output directory |
| `--with <addon>` | Enable `metadata` or `server` artifacts; repeatable |
| `--operation <operationId>` | Generate an exact operation ID; repeatable |
| `--route <METHOD /path>` | Generate an exact method/path template; repeatable |
| `--diagnostics-format human\|json` | Select human-readable or versioned JSON diagnostics |
| `--diagnostic-mode fail-fast\|collect` | `fail-fast` stops on blocking errors; `collect` reports additional issues where checks remain possible |
| `--fail-on-resource-omission` | Fail instead of warning when a generated operation loses its resource API capability |

Choose either `--check` or `--incremental` for a run. `--output` expects a
directory path; standard output is not a supported generation destination.

For Go, the CLI derives the import path from the nearest `go.mod` above the
output and its module-relative output path. Explicit `--go-import-path` takes
precedence over `[golang].import_path`; discovery runs only when both are omitted.
Supply an explicit path when no module exists or when checking without `--output`.
Explicit empty values are invalid. Module files are never modified.

## `compat` {#compat}

```text
openapi-sdkgen compat [options]
```

Report the changes between two documents that affect code using the generated SDK.
See [Check for breaking SDK changes](../guide/compare.md) for the workflow.

| Option | Meaning |
| --- | --- |
| `--baseline <source>` | Document of the SDK in use: JSON/YAML file, `file://` or HTTP(S) URL, or `-` for stdin |
| `--input <source>` | Document to compare with the baseline; same source types |
| `--target golang` | Compare the generated Go declarations |
| `--config <path>` | Reuse the input, target, selection, add-on, and reference settings of a generation TOML file |
| `--with <addon>` | Add-on your SDK is generated with; documents with webhooks or callbacks need `server`; repeatable |
| `--operation <operationId>` | Compare an exact operation ID; repeatable |
| `--route <METHOD /path>` | Compare an exact method and OpenAPI path template; repeatable |
| `--acknowledge <id>` | Accept one breaking change by its reported ID; repeatable |
| `--format text\|json` | Text by default, or versioned JSON |
| `--schema-extension <path>` | Schema vocabulary manifest; repeatable |
| `--diagnostics-format human\|json` | Diagnostics on standard error |
| `--diagnostic-mode fail-fast\|collect` | Diagnostic collection mode |

`--baseline` is always required. `--input` and `--target` are required unless
the configuration supplies them. Only one of the two sources can be `-`.
No import path or `go.mod` is needed.

The root selection and named clients in a configuration are compared as one
combined selection. Without a selection, the command compares every API.
With `--operation` or `--route`, named clients are left out. An ID or route
must exist in at least one of the documents.

With the `server` add-on, the command also compares
[webhook and callback handlers](../guide/compare.md#handlers). Webhooks are
always compared, and callbacks follow the selection of their API.

The command accepts the [generation input options](#input-source-options)
except `--update-ref-lock`. `--input-base` applies to the document read from
stdin. `--ref-lock` applies to both documents; without it, each local document
uses its own default lock. Request headers and TLS settings apply to HTTP(S)
sources; when both documents are remote, they must share one origin.

### JSON result {#compat-json}

| Field | Value |
| --- | --- |
| `schemaVersion` | `1` |
| `target` | `golang` |
| `baseline`, `candidate` | `title`, document `version`, and `openapiVersion` of each document |
| `summary` | `breaking`, `acknowledged`, `warning`, and `compatible` counts |
| `changes` | Breaking changes first, then warnings and compatible changes |
| `notCompared` | Always empty. Version 1.5.1 lists `callbacks` and `webhooks` here, because it does not compare them |
| `unusedAcknowledgements` | `--acknowledge` values that match no breaking change |

Each change contains `id`, `class`, `kind`, `path`, `operations`, and
`acknowledged`. The `id` joins `kind` and `path` with a colon. Each entry in
`operations` has a `route`, and an `operationId` when the document declares one.
The `route` is the method and path of an API, or the location of a webhook or
callback in the document, such as `#/webhooks/todoCompleted/post`.
`baseline` and `candidate` hold the old and new declarations; a side without a
declaration is omitted.

The exit status is nonzero when a breaking change is not acknowledged, or when
an input cannot be read or compared. Standard output contains only the report.

## Project configuration

Use `--config <path>` when a project repeatedly uses the same generation
settings:

```toml
source = "./openapi.yaml"
target = "golang"
output = "./internal/api"
incremental = true

[golang]
import_path = "example.com/consumer/internal/api"
```

```sh
openapi-sdkgen generate --config ./openapi-sdkgen.toml
```

Supported config keys are intentionally narrower than the complete CLI surface:

| Config key | CLI equivalent |
| --- | --- |
| `source` | `--input` |
| `target` | `--target` |
| `output` | `--output` |
| `addons` | repeatable `--with` |
| `selection.operations` | repeatable `--operation` |
| `selection.routes` | repeatable `--route` |
| `clients.<name>.selection.operations` | Config-only named client operation IDs |
| `clients.<name>.selection.routes` | Config-only named client routes |
| `incremental` | `--incremental` |
| `golang.import_path` | `--go-import-path` |
| `golang.package` | `--go-package` |
| `diagnostics_format` | `--diagnostics-format` |
| `diagnostic_mode` | `--diagnostic-mode` |
| `fail_on_resource_omission` | `--fail-on-resource-omission` |
| `input.base` | `--input-base` |
| `input.headers_from_env` | repeatable `--http-header-env` |
| `input.tls_client_cert` | `--tls-client-cert` |
| `input.tls_client_key` | `--tls-client-key` |
| `input.tls_ca_file` | `--tls-ca-file` |
| `references.allow` | repeatable `--allow-remote-ref` |
| `references.lock` | `--ref-lock` |
| `references.offline` | `--offline` |
| `schema.extensions` | repeatable `--schema-extension` |

Configuration loading is explicit. The CLI does not search the current directory,
parent directories, the home directory, or a global config location. Without
`--config`, existing CLI-only behavior is unchanged.

Relative local paths in the config are resolved from the config file directory,
not from the process working directory. This applies to the local OpenAPI source,
output directory, input base, TLS certificate/key/CA files, reference lock, and
schema-extension manifests. HTTP(S) URLs, `file://` URLs, and stdin `-` keep
their normal source semantics.

CLI flags override config values. For repeatable options, one or more explicit
CLI occurrences replace the complete config list instead of appending to it.
This rule applies to selected operation IDs and routes, add-ons, remote-reference origins, schema extensions, and
HTTP header environment mappings. Explicit boolean values such as
`--offline=false` also override config booleans.

The config file can map HTTP header names only to **environment-variable names**.
It does not accept a credential value field. Keep the secret in the environment:

```toml
[input.headers_from_env]
Authorization = "OPENAPI_TOKEN"
```

`--config` selects the config file and is not itself a config key. `--check`,
`--update-ref-lock`, and `--help` remain CLI-only execution controls. Persistent
generation policies, including `--fail-on-resource-omission`, have matching TOML
keys. Unknown TOML keys are rejected so misspelled settings cannot be silently ignored.

## API selection {#api-selection}

Generate a subset by combining exact operation IDs and routes:

```sh
openapi-sdkgen generate --input ./openapi.yaml --target golang --go-import-path example.com/consumer/internal/api \
  --output ./internal/api --operation listTasks --route 'GET /tasks/{task-id}'
```

The two lists form a union. Route parameters retain their OpenAPI names and
braces; standard methods use uppercase (`GET`, `POST`, etc.). Names are exact,
case-sensitive matches, with no wildcards. An absent selection generates all
APIs; an explicit empty selection or an unmatched name is an error.

In TOML, use `[selection]` with `operations` and `routes` arrays. A CLI
`--operation` list replaces only `selection.operations`; configured routes
remain in effect. A CLI `--route` list replaces only `selection.routes`.

See [Generate only the APIs you need](../guide/selective-client.md#generation)
for Link dependencies, server support, and updating a generated SDK.

### Named clients {#named-clients}

Use `[clients.<name>.selection]` to assign APIs to `clients/<name>/index.ts`:

```toml
[clients.orders.selection]
operations = ["listOrders", "createOrder"]
```

Each client requires a nonempty selection and accepts only `selection` settings.
The input document, target, output, and add-ons are shared. Root `[selection]`
and CLI selection overrides apply independently; omitting root `[selection]`
exposes the named selections' union at the root. Shared generation includes only
the root and named selections plus required Link dependencies. Client names are lowercase ASCII letters, digits, and
hyphens, starting with a letter, with a maximum of 64 characters; Windows device
names are reserved. See [Generate a client for each feature](../guide/named-clients.md)
for imports, Links, and updates.

## Fresh, incremental, and check modes

Fresh generation creates a new output directory:

```sh
openapi-sdkgen generate \
  --input ./openapi.yaml \
  --target golang --go-import-path example.com/consumer/internal/api \
  --output ./internal/api
```

Use `--incremental` after the first successful generation to update the same
managed directory. The output manifest controls which files may be replaced or
removed; unmanaged files are preserved.

Omit `--output` to check whether the document can generate an SDK:

```sh
openapi-sdkgen generate \
  --input ./openapi.yaml \
  --target golang --go-import-path example.com/consumer/internal/api \
  --check
```

Add an existing managed output to verify checked-in generated source while
leaving the directory unchanged:

```sh
openapi-sdkgen generate \
  --input ./openapi.yaml \
  --target golang --go-import-path example.com/consumer/internal/api \
  --check \
  --output ./internal/api
```

The managed check fails for generated content/path drift, a generation
fingerprint change, edited or missing owned files, an invalid manifest, or an
unmanaged path conflict.

See [Generate and verify an SDK](../guide/generate.md) for the intended CI and
regeneration workflows.

## Diagnostics

The default format is `human`. Use JSON when another tool needs structured
output:

```sh
openapi-sdkgen generate \
  --input ./openapi.yaml \
  --target golang --go-import-path example.com/consumer/internal/api \
  --check \
  --diagnostics-format json 2> diagnostics.json
```

The JSON report includes counts, diagnostics, and `coverage`, which describes the
checks completed. Its current format is `schemaVersion: 4`. Each diagnostic has
a stable issue `id`, a location, and a message. Parse the report according to
its `schemaVersion`.

Use `--diagnostic-mode collect` to report additional issues where checks remain
possible. Blocking errors produce a non-zero exit and stop SDK generation.
The default mode is `fail-fast`.

Read `severity`, `scope`, and `effect` together to understand a diagnostic's
impact. `scope: document` with `effect: block` stops SDK generation.
`scope: operation` with `effect: omit-operation` omits the affected operation;
`scope: capability` with `effect: omit-capability` omits the affected SDK feature.

Diagnostic reports are written to stderr; generated artifacts are written to the
output directory.

If a resource method cannot be exposed because names or types collide, generation
reports `SDKGEN-W513`. The operation remains available through `Operations` and
`Routes`. Use `--fail-on-resource-omission` in CI to fail on this loss of a resource
shortcut; the project-config key is `fail_on_resource_omission = true`.

### Internal failures

Unexpected failures print a cause and, when available, a diagnostic report path
to stderr. Include that report when reporting a generator bug.
`--diagnostics-format json` controls generation diagnostics; unexpected internal
failure messages remain plain text.

## Input source options

### `--input <source>`

Accepted sources:

```sh
# Local file
openapi-sdkgen generate --input ./openapi.yaml --target golang --go-import-path example.com/consumer/internal/api --check

# file URL
openapi-sdkgen generate --input file:///workspace/openapi.yaml --target golang --go-import-path example.com/consumer/internal/api --check

# HTTP(S) URL
openapi-sdkgen generate --input https://api.example.test/openapi.yaml --target golang --go-import-path example.com/consumer/internal/api --check

# stdin
cat ./openapi.yaml | openapi-sdkgen generate --input - --target golang --go-import-path example.com/consumer/internal/api --check
```

### `--input-base <source>`

Use this when stdin needs a base location for relative references:

```sh
curl https://api.example.test/openapi.yaml | \
  openapi-sdkgen generate \
    --input - \
    --input-base https://api.example.test/openapi.yaml \
    --target golang --go-import-path example.com/consumer/internal/api \
    --check
```

File and URL inputs already provide their own base.

## Authenticated HTTP(S) input

### `--http-header-env <header=env>`

Maps an HTTP header name to an environment-variable name. The environment
variable's value becomes the complete header value.

```sh
export OPENAPI_TOKEN='Bearer example-token'

openapi-sdkgen generate \
  --input https://api.internal.example/openapi.yaml \
  --http-header-env Authorization=OPENAPI_TOKEN \
  --target golang --go-import-path example.com/consumer/internal/api \
  --check
```

Pass the environment-variable name, as in `Authorization=OPENAPI_TOKEN`.
`Authorization=$OPENAPI_TOKEN` and `Authorization=${OPENAPI_TOKEN}` invoke shell
expansion, placing the secret value in argv and violating the expected
`Header-Name=ENV_VAR` syntax.

The option is repeatable. Environment variables must exist and contain a
non-empty valid header value. Duplicate header names are rejected. `Host`,
`Cookie`, connection-management headers, proxy authorization, and other
unsafe transport-controlled headers cannot be mapped.

Mapped request headers require an `https://` root input. The CLI rejects
`--http-header-env` before opening a request when the root input uses `http://`.

### `--tls-client-cert <path>` and `--tls-client-key <path>`

Supply a PEM client certificate and private key together for HTTPS input.

### `--tls-ca-file <path>`

Add PEM certificate authorities for the HTTPS input. This extends the certificate trust set while preserving normal TLS verification.

Mapped headers, client certificates, and private CA settings are protected input
credentials scoped to the root OpenAPI origin. Root redirects must remain on
that exact origin (scheme, host, and port), and only same-origin requests receive
the protected transport settings. Cross-origin remote references use the separate
`--allow-remote-ref` policy.

## OpenAPI source metadata {#metadata-addon}

Include the original OpenAPI document in the SDK when a documentation tool or
script needs to read it. Add `--with metadata` to generation:

```sh
openapi-sdkgen generate --input ./openapi.yaml --target golang --go-import-path example.com/consumer/internal/api \
  --with metadata --output ./internal/api
```

For a configuration file, set `addons = ["metadata"]`. To also generate server
handlers, use `addons = ["server", "metadata"]` or repeat `--with` for both.
See [OpenAPI metadata](./client-api.md#openapi-metadata) for the generated exports.

## Go server add-on

`--with server` generates `net/http` webhook and callback handlers. Your application owns the listener. See [server API](./server-api.md).

## Remote `$ref` options

Remote references use an explicit allowlist and integrity lock for reproducible,
fail-closed resolution.

| Option | Meaning |
| --- | --- |
| `--allow-remote-ref <origin>` | Allow one exact HTTPS origin for remote `$ref`; repeatable |
| `--ref-lock <path>` | Use an explicit remote-reference/schema-extension integrity lock |
| `--update-ref-lock` | Create or update accepted reference/extension digests after successful compilation |
| `--offline` | Resolve remote references from the locked local cache with no network fetch |

For a local input file, the default lock path is
`<input>.openapi-sdkgen.lock`.

First use of a cross-origin reference:

```sh
openapi-sdkgen generate \
  --input ./openapi.yaml \
  --target golang --go-import-path example.com/consumer/internal/api \
  --allow-remote-ref https://schemas.example.test \
  --update-ref-lock \
  --output ./internal/api
```

Later runs omit `--update-ref-lock` and verify remote content against the lock.

Same-origin relative references from an HTTP(S) root input are allowed as part
of that input. URL/stdin roots require an explicit `--ref-lock` for remote
`$ref` fetching because no local input filename exists for the default lock
path. A different origin additionally needs `--allow-remote-ref`.
Credentials configured for the root origin remain scoped to that origin.

## Schema extensions

### `--schema-extension <manifest>`

Registers a trusted local compiler for a required custom JSON Schema vocabulary. Repeat the option when more than one manifest is needed.

Schema extensions handle required custom JSON Schema vocabularies. SDK-specific
OpenAPI `x-*` fields are documented under
[OpenAPI x-* extensions](./extensions.md).

A schema-extension manifest is versioned, names the vocabulary URI(s), points to
an executable and arguments, and pins the executable by SHA-256. Extension
digests share the reference integrity lock. The first accepted version therefore
requires `--update-ref-lock`.

For local OpenAPI files the lock path can be derived automatically. Schema
extensions with URL or stdin root input require an explicit `--ref-lock`.

The executable runs during generation and lowers the custom vocabulary to ordinary
JSON Schema. Treat it as trusted local code running with the generation process's
permissions; generated source contains the lowered schema semantics.

See [Custom JSON Schema vocabularies](../guide/schema-vocabularies.md) for the
manifest shape, trust model, and first-run/steady-state commands.
