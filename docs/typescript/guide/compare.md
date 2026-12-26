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
  --target typescript
```

In this example, the new document makes `dueAt` nullable, drops the description
of `title`, and adds an optional `cursor` parameter:

```text
BREAKING became-nullable:ComponentOutput<"Task">.dueAt
  GET /tasks (listTasks)
  - string
  + string | null

WARNING documentation-changed:ComponentOutput<"Task">.title
  GET /tasks (listTasks)
  - Title shown in the task list.

COMPATIBLE field-added:GET /tasks input.query.cursor
  GET /tasks (listTasks)
  + string

1 breaking, 0 acknowledged, 1 warning, 1 compatible
```

Each change starts with its class and ID. The lines below it name the affected
APIs, then the old and new declarations. The command does not generate or update
an SDK.

Both sources accept a file, a URL, or `-` for standard input. To compare with
the document in your main branch:

```sh
git show origin/main:openapi.yaml | \
  openapi-sdkgen compat --baseline - --input ./openapi.yaml --target typescript
```

This works for a document in a single file. If yours refers to other files, check
out the old version of all of them. Otherwise the old document is read together
with the new files, and changes in those files are not reported:

```sh
git worktree add ../api-main origin/main
openapi-sdkgen compat \
  --baseline ../api-main/openapi.yaml \
  --input ./openapi.yaml \
  --target typescript
```

## Understand the classes {#classes}

A `breaking` change can stop your code from compiling, or hand it a value it
does not expect:

- a call, field, enum value, or declared response is removed or renamed;
- a type changes;
- new input is required;
- an API needs a credential that it did not need before;
- an error code moves to another category;
- a response value can now be `null`, missing, or a new enum member.

A `warning` keeps the same types. The description changed or was removed,
including formats and constraints such as `pattern` and `maximum`.

A `compatible` change only adds something:

- a new API, response field, or optional input;
- a request value that was not accepted before;
- a response declared for another status code.

The rules follow the types you use in code. TypeScript compares types by their
structure, so moving an inline schema into a named component of the same shape
is not a change. Results can differ for another target: compare once for each
SDK you generate.

`compat` compares declarations, not server behavior. A changed `pattern` or
`format` keeps the same TypeScript type and appears as a warning, although the
server may now reject some values.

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
  --target typescript \
  --with server
```

The report then covers your webhook and callback handlers too. In this example,
the new document replaces the `completed` field of a webhook with `status`:

```text
BREAKING field-removed:#/webhooks/todoCompleted/post context.body.completed
  #/webhooks/todoCompleted/post
  - boolean

COMPATIBLE field-added:#/webhooks/todoCompleted/post context.body.status
  #/webhooks/todoCompleted/post
  + string

1 breaking, 0 acknowledged, 0 warning, 1 compatible
```

Your application chooses the URL that receives a webhook or callback, so the
report shows its location in the document instead.

A handler reads the request and returns the response, so the direction is the
reverse of an API call:

- a new request field is compatible, but a field that is removed or becomes
  optional is breaking, and so is a new enum value;
- a new optional response field is compatible, but a new required one is
  breaking;
- removing a declared response is breaking unless another declared response,
  such as `default`, still accepts it;
- a credential that the sender did not need before is breaking.

When you select APIs, only the callbacks of those APIs and the reusable callbacks
they refer to are compared. Webhooks are always compared.

## Check changes in CI {#ci}

The command fails while the report contains a breaking change. When you accept
one, pass its ID to `--acknowledge`:

```sh
openapi-sdkgen compat \
  --baseline ./openapi-old.yaml \
  --config ./openapi-sdkgen.toml \
  --acknowledge 'became-nullable:ComponentOutput<"Task">.dueAt'
```

Quote the ID, because it can contain spaces and quotation marks. Repeat the
option for each accepted change. The report keeps showing acknowledged changes,
and lists acknowledgements that no longer match so that you can remove them.

For scripts, `--format json` writes the same changes with their ID, class, APIs,
and declarations. See the [CLI reference](/typescript/reference/cli#compat) for every
option and field.
