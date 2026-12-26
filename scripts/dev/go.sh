#!/usr/bin/env bash
source "$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)/scripts/lib/commands.sh"
set -- "${SCRIPT_ARGS[@]}"
cd "$ROOT"
STATICCHECK_VERSION=v0.8.2
command="${1:-help}"
shift || true
case "$command" in
  help|--help|-h)
    printf 'Go commands: build, test, vet, staticcheck, fmt, fmt-check, mod-tidy, mod-tidy-check, mod-verify, race, fuzz, coverage\nChecks are read-only except fmt/mod-tidy. Build/coverage write .tmp artifacts. staticcheck checks the generator and Go SDKs generated into a temporary module. --verbose prints full redacted diagnostics.\n' >&2
    exit 0 ;;
esac
if [[ "${1:-}" == --help ]]; then
  script_error "go.sh $command [tool arguments...]" 'Artifacts: .tmp/bin, .tmp/coverage. fmt/mod-tidy modify source/module files.'
  exit 0
fi
case "$command" in
  build)
    mkdir -p "$ROOT/.tmp/bin"
    run_step 'Go build' go build -o "$ROOT/.tmp/bin/openapi-sdkgen" "$@" ./cmd/openapi-sdkgen ;;
  # Generated SDK consumer tests share one package's cumulative timeout.
  # Keep their individual subprocess limits in the test helpers.
  test) run_step 'Go test' go test -timeout=20m "$@" ./... ;;
  vet|fmt) run_step "Go $command" go "$command" "$@" ./... ;;
  staticcheck)
    mkdir -p "$ROOT/.tmp"
    temporary="$(mktemp -d "$ROOT/.tmp/go-staticcheck.XXXXXX")"
    trap 'rm -rf "$temporary"' EXIT
    run_step 'build staticcheck' env GOBIN="$temporary/bin" go install "honnef.co/go/tools/cmd/staticcheck@$STATICCHECK_VERSION"
    run_step 'generator static analysis' "$temporary/bin/staticcheck" -checks 'SA*,U1000' ./...
    run_step 'build Go SDK generator' go build -o "$temporary/generator" ./cmd/openapi-sdkgen
    # Together these inputs emit every client and server runtime template.
    # Staticcheck treats all declarations in generated files as used.
    module="$temporary/module"
    mkdir "$module"
    printf 'module example.test/consumer\n\ngo 1.27.0\n' >"$module/go.mod"
    for input in fixtures/support-gaps/oas32-normative typescript/fixtures/{contract.openapi,execution-media.openapi} typescript/fixtures/runtime-features/client/{response-multipart,wildcard}; do
      name="$(basename "$input" .openapi | tr -d -)"
      run_step "generate Go SDK: $name" "$temporary/generator" generate --input "$ROOT/test/$input.json" --target golang --with server --go-import-path "example.test/consumer/$name" --output "$module/$name"
    done
    cd "$module"
    GOWORK=off GOPROXY=off run_step 'generated Go static analysis' "$temporary/bin/staticcheck" -checks 'SA*' ./... ;;
  fmt-check)
    files=()
    while IFS= read -r -d '' file; do [[ -f "$file" ]] && files+=("$file"); done < <(git ls-files -co --exclude-standard -z -- '*.go')
    unformatted="$(gofmt -l "${files[@]}")"
    if [[ -n "$unformatted" ]]; then script_error "unformatted Go files:" "$unformatted"; exit 1; fi
    script_note 'ok Go format' ;;
  mod-tidy) run_step 'Go module tidy' go mod tidy "$@" ;;
  mod-tidy-check) run_step 'Go module tidy check' go mod tidy -diff "$@" ;;
  mod-verify) run_step 'Go module verify' go mod verify "$@" ;;
  race) run_step 'Go race detector' go test -race "$@" ./internal/compiler ./internal/output ./internal/goruntime/... ./scripts/compat-benchmark ;;
  fuzz)
    duration="${FUZZ_TIME:-3s}"
    for target in './internal/diagnostic FuzzSafeSourceDisplay' './internal/output FuzzSafeArtifactPath' './internal/compiler FuzzJSONPointerTokenRoundTrip' './internal/compiler FuzzRemoteReferenceURLSyntax' './internal/goruntime/ecmaregexp FuzzCompile' './internal/goruntime/ecmaregexp FuzzMatcher' './internal/goruntime/unicode17 FuzzNFCIdempotence' './internal/goruntime/urlstd FuzzURLRoundTrip' './internal/goruntime/urlstd FuzzPunycode'; do
      read -r package name <<<"$target"
      run_step "$name" go test "$package" -run='^$' -fuzz="^$name$" -fuzztime="$duration"
    done ;;
  coverage)
    mkdir -p "$ROOT/.tmp/coverage"
    run_step 'Go test with coverage' go test -covermode=atomic -coverprofile="$ROOT/.tmp/coverage/go.out" "$@" ./...
    go tool cover -func="$ROOT/.tmp/coverage/go.out" | tail -1 >&2 ;;
  *) script_error "unknown Go command: $command"; exit 2 ;;
esac
