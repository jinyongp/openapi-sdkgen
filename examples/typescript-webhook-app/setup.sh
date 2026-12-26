#!/usr/bin/env bash
set -euo pipefail
directory="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
"${SDKGEN_BIN:-openapi-sdkgen}" generate \
  --input "$directory/openapi.yaml" \
  --target typescript \
  --with server \
  --output "$directory/src/generated/api" --incremental
npx --yes pnpm@12.31.0 --dir "$directory" install --frozen-lockfile
npx --yes pnpm@12.31.0 --dir "$directory" run build
