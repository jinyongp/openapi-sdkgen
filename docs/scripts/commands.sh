#!/usr/bin/env bash
source "$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)/scripts/lib/commands.sh"
set -- "${SCRIPT_ARGS[@]}"
command="${1:-help}"
shift || true
if [[ "$command" == help || "$command" == --help || "${1:-}" == --help ]]; then
  printf 'Documentation commands: install, lock, format, format-check, validate, verify, dev, build, preview\ninstall/lock use the network; lock updates the lockfile. format rewrites code blocks; format-check is read-only. validate/build write documentation assets. dev/preview serve on DOCS_PORT.\n' >&2
  exit 0
fi
require_system_node
select_pnpm "$ROOT/docs"
pnpm_docs() { "${PNPM[@]}" --dir "$ROOT/docs" "$@"; }
case "$command" in
  install) run_step 'Documentation dependencies' pnpm_docs install --frozen-lockfile "$@" ;;
  lock) run_step 'Documentation lockfile' pnpm_docs install --lockfile-only "$@" ;;
  format) run_step 'Documentation code format' pnpm_docs run docs:format "$@" ;;
  format-check) run_step 'Documentation code format check' pnpm_docs run docs:format:check "$@" ;;
  validate) run_step 'Documentation validation' pnpm_docs run docs:validate "$@" ;;
  build) run_step 'Documentation build' pnpm_docs run docs:build "$@" ;;
  verify)
    run_step 'Documentation TypeScript' node "$ROOT/docs/scripts/typecheck-docs.mjs"
    run_step 'Built documentation contracts' node "$ROOT/docs/scripts/validate-built-docs.mjs"
    run_step 'Downloaded example consumers' node "$ROOT/docs/scripts/verify-example-downloads.mjs"
    run_step 'Documentation tool tests' pnpm_docs run docs:validate:test
    ;;
  dev|preview)
    run_live diagnostic "documentation $command" "${PNPM[@]}" --dir "$ROOT/docs" run "docs:$command" --host 127.0.0.1 --port "${DOCS_PORT:-4173}" --strictPort "$@" ;;
  *) script_error "unknown documentation command: $command"; exit 2 ;;
esac
