#!/usr/bin/env bash
source "$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)/scripts/lib/commands.sh"
set -- "${SCRIPT_ARGS[@]}"
if [[ "${1:-}" == --help ]]; then
  echo 'playground.sh: builds the WASM generator, checks both source targets, ZIP contents and an offline Go HTTP consumer' >&2
  exit 0
fi
select_pnpm "$ROOT/docs"
run_step 'Playground WASM generation and ZIP' "${PNPM[@]}" --dir "$ROOT/docs" run playground:test
