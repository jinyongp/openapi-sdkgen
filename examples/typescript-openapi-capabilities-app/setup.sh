#!/usr/bin/env bash
set -euo pipefail

directory="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cli="${SDKGEN_BIN:-openapi-sdkgen}"

rm -rf "$directory/src/generated/capabilities-sdk"
"$cli" generate \
  --input "$directory/openapi.json" \
  --target typescript \
  --with server \
  --with metadata \
  --output "$directory/src/generated/capabilities-sdk"
npx --yes pnpm@12.31.0 --dir "$directory" install --frozen-lockfile
npx --yes pnpm@12.31.0 --dir "$directory" run build
