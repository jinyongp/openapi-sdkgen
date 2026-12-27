# AGENTS.md

## Commands

Use `devtools run COMMAND:TARGET ARG...` for local project work. Devtools selects this
worktree, environment, ports, and the local Node version. Discover commands with
`devtools command list`; inspect one with `devtools command inspect NAME` and
`devtools run COMMAND:TARGET --help`. Script ownership and output policy are described
in [scripts/README.md](scripts/README.md).

CI prepares the required toolchain and calls the same SSOT scripts directly.
Task composition calls scripts directly and does not reselect the environment.
Command names put the operation before the target groups listed in
[scripts/README.md](scripts/README.md).
Arguments follow the command name directly; a devtools separator is unnecessary.

```txt
devtools run build:dev
devtools run test:dev
devtools run ci:dev [go|go-core|go-consumers SHARD COUNT|typescript-generator [SHARD COUNT]|typescript-runtime|typescript-matrix|typescript-tools|compiler VERSION [all|consumers|declarations]]
devtools run check:dev
devtools run sdk:generate INPUT OUTPUT [TARGET]
devtools run check:generate INPUT [TARGET] [-- GENERATOR_OPTIONS...]
devtools run typescript:verify
devtools run compilers:verify [all|5.7.3|5.9.3|6.0.3|7.1.2]
devtools run coverage:dev
devtools run typescript:verify coverage
```

Ordinary CI checks each suite once. `check:dev` adds cross-builds and example clients.
Coverage and performance measurement are optional commands, not fixed percentage
or literal-source gates in ordinary CI.

## TypeScript declarations

TypeScript source and generated TypeScript use named interfaces or type aliases
for object shapes, explicit function return types (including callbacks), and
explicit variable types. Keep inference at language boundaries where annotations
are unavailable, such as `for...of` bindings; preserve exact public literal types.
Give each internal object contract one canonical interface or type alias. Import
and reuse it, or derive a view with indexed, mapped, or utility types. Avoid
copying its fields into another declaration; separate public schema identities
keep their own contracts.

Documentation usage examples rely on inferred return and variable types. Explicit
types belong in examples that teach type APIs or require an input contract.
TypeScript installation is optional for SDK generation; show compiler setup only
with optional type-checking steps.
Public documentation focuses on product usage, choices, constraints, and
troubleshooting. Keep internal development commands, worktree paths, implementation
history, and test-suite bookkeeping in internal development documentation.
Public benchmark results come from GitHub Actions and link to the measured run.
Keep personal machine specifications out of prose, downloads, and build assets.

## Documentation

Korean documentation uses natural Korean for general concepts in prose, headings,
navigation, tables, and page UI. Code blocks, including comments, sample values,
and expected output, use the same English examples in every locale. Exact code identifiers,
commands, and literal values use inline code; product and standard names keep
their official spelling. Review each Korean page as native writing.

```txt
devtools run install:docs
devtools run validate:docs
devtools run build:docs
devtools run dev:docs
devtools run preview:docs
devtools run lock:docs
```

Use `devtools process start dev:docs --request-id UUID` for a managed server and wait for readiness
before using it. Stop the returned execution when finished.

## Release

```txt
devtools run publish:release [--dry-run|-n | --yes|-y] [--prerelease ID] [--resume TAG]
```

The command requests a version plan for remote `main` without running product
checks. `--yes` requires successful push CI for the exact source commit, waits
for a running CI, and checks release builds and examples before publication.
Local edits and commits are not pushed. Releaseway's `source-tag` strategy calculates
the version and binds an annotated tag directly to the verified source without
changing `main`. Its unmodified plan is restored by immutable artifact ID and
verified digest, then resumed for tag creation. The built-in `GITHUB_TOKEN` creates the tag and explicitly
dispatches publication at that tag; no release App or new credential is needed.
Main runs only plan or tag; publication runs at the tag. `.github/releaseway.yml`
owns version-series and bump policy. Source-bound tag plans are saved as workflow
artifacts; retries reuse the same tag for the same source and channel.
`--resume` dispatches the workflow at the existing tag for exact npm provenance.
`rerun-unassigned.yml` reruns CI and Release jobs that GitHub cancelled without a
runner, up to the fourth attempt; other failures need a manual decision.
Releaseway standard generates GitHub release notes. Add breaking-change and
migration explanations there; retries preserve published release bodies.

## Output

Successful commands show the essential result; failures show the actual cause
and bounded diagnostics under `.tmp/runs/`. Human explanations use stderr;
JSON and exports use stdout. Logs and terminal output redact credentials before
storage/display. `--verbose` requests full redacted output for one invocation
and warns on stderr before work starts. Prefer default commands for routine work.
