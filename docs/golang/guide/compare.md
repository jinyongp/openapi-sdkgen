# Check for breaking SDK changes

Use `compat` before you update an SDK to a new OpenAPI document. It compares the
declarations generated from two documents and reports the changes that break
code using the SDK.

## Compare two documents {#compare}

Pass the document your current SDK was generated from as `--baseline`, and the
new document as `--input`:

```sh
openapi-sdkgen compat \
  --baseline ./openapi-old.yaml \
  --input ./openapi.yaml \
  --target golang
```

In this example, the new document makes `dueAt` nullable, drops the description
of `title`, and adds an optional `cursor` parameter:

```text
BREAKING type-changed:models.TaskOutput.DueAt
  GET /tasks (listTasks)
  - string
  + types.Nullable[string]

WARNING documentation-changed:models.TaskOutput.Title
  GET /tasks (listTasks)
  - Title shown in the task list.

COMPATIBLE field-added:models.ListTasksQuery.Cursor
  GET /tasks (listTasks)
  + types.Optional[string]

1 breaking, 0 acknowledged, 1 warning, 1 compatible
```

Each change starts with its class and ID. The lines below it name the affected
APIs, then the old and new declarations. The command does not generate or update
an SDK, and needs no `go.mod` or import path.

Both sources accept a file, a URL, or `-` for standard input. To compare with
the document in your main branch:

```sh
git show origin/main:openapi.yaml | \
  openapi-sdkgen compat --baseline - --input ./openapi.yaml --target golang
```

This works for a document in a single file. If yours refers to other files, check
out the old version of all of them. Otherwise the old document is read together
with the new files, and changes in those files are not reported:

```sh
git worktree add ../api-main origin/main
openapi-sdkgen compat \
  --baseline ../api-main/openapi.yaml \
  --input ./openapi.yaml \
  --target golang
```

## Understand the classes {#classes}

A `breaking` change can stop your code from compiling, or make the SDK reject
input that worked before:

- a call, method, field, or constant is removed or renamed;
- a type or a function signature changes;
- new input is required;
- an API needs a credential that it did not need before;
- an error code moves to another category.

A `warning` keeps the same types. The description changed or was removed,
including formats and constraints such as `pattern` and `maximum`.

A `compatible` change only adds something: a new API, response field, optional
input, constant, or method.

The rules follow the types you use in code. Go compares types by name, so a
field that changes from `string` to `models.TimestampOutput` is breaking even
when both hold text. A named type that stays available as an alias is not a
change. Results can differ for another target: compare once for each SDK you
generate.

A new enum value in a response is compatible, because Go code still compiles.
Check that your `switch` statements handle unknown values.

`compat` compares declarations, not server behavior. A changed `pattern` or
`format` keeps the same Go type and appears as a warning, although the server
may now reject some values.

## Compare only the APIs you use {#selection}

If your project generates an SDK from a configuration file, reuse it. The file
supplies the new document, the target, and the selected APIs:

```sh
openapi-sdkgen compat --baseline ./openapi-old.yaml --config ./openapi-sdkgen.toml
```

You can also select APIs with `--operation listTasks` or
`--route 'GET /tasks/{task-id}'`. A selected API that is missing from the new
document is reported as `operation-removed`. The selection fails only when
neither document contains the API.

## Documents with webhooks or callbacks {#handlers}

When a document contains webhooks or callbacks, add `--with server`, as you do
to generate the SDK. A configuration file that lists `server` in `addons` needs
no extra option.

```sh
openapi-sdkgen compat \
  --baseline ./openapi-old.yaml \
  --input ./openapi.yaml \
  --target golang \
  --with server
```

`compat` compares the code that calls APIs. It does not compare webhook and
callback handlers, and the report ends with a reminder:

```text
Not compared: webhooks of the server add-on
0 breaking, 0 acknowledged, 0 warning, 0 compatible
```

Compile your handlers against the updated SDK to find changes that affect them.

## Check changes in CI {#ci}

The command fails while the report contains a breaking change. When you accept
one, pass its ID to `--acknowledge`:

```sh
openapi-sdkgen compat \
  --baseline ./openapi-old.yaml \
  --config ./openapi-sdkgen.toml \
  --acknowledge type-changed:models.TaskOutput.DueAt
```

Quote an ID that contains spaces or parentheses. Repeat the option for each
accepted change. The report keeps showing acknowledged changes, and lists
acknowledgements that no longer match so that you can remove them.

For scripts, `--format json` writes the same changes with their ID, class, APIs,
and declarations. See the [CLI reference](../reference/cli.md#compat) for every
option and field.
