#!/usr/bin/env bash
set -euo pipefail

# Run all 20 native Go func Fuzz* targets with configurable -fuzztime.
# Usage: bash scripts/run_native_fuzz.sh [fuzztime]
# Example: bash scripts/run_native_fuzz.sh 30s

FUZZTIME="${1:-5s}"

TARGETS=(
  "pkg/api:FuzzRecordsFilter"
  "pkg/api:FuzzRLSEvaluateRule"
  "pkg/auth:FuzzAuthTokenAndPrivilege"
  "pkg/catalog/virtual:FuzzVirtualCatalogLexer"
  "pkg/cdc:FuzzArrowCoerce"
  "pkg/execution:FuzzEvalBoundaries"
  "pkg/planner:FuzzPlannerParseSelect"
  "pkg/proc:FuzzLexerParserAndFold"
  "pkg/proc/parser/antlr:FuzzANTLRFallbackParser"
  "pkg/sqlutil:FuzzTokenizerAndParams"
  "pkg/sqlutil:FuzzLikeAndSelectClauses"
  "pkg/storage:FuzzDecodeTuple"
  "pkg/storage:FuzzJSONAndDecimal"
  "pkg/storage:FuzzIndexKeyCodec"
  "pkg/storage/memengine:FuzzReplayWAL"
  "pkg/wire:FuzzParseCopyFieldVal"
  "pkg/wire:FuzzPGWireNumericAndCopyLine"
  "pkg/wire/tds:FuzzDecodeTDSStringForCol"
  "pkg/wire/tds:FuzzTDSPacketAndToken"
  "pkg/wire/tds:FuzzTDSRPCOutput"
)

echo "Running ${#TARGETS[@]} native Go fuzz targets (fuzztime=${FUZZTIME})"
for entry in "${TARGETS[@]}"; do
  pkg="${entry%%:*}"
  fn="${entry##*:}"
  echo "=== ./${pkg} : ${fn} ==="
  go test -tags wiredtiger -run='^$' -fuzz="^${fn}\$" -fuzztime="${FUZZTIME}" "./${pkg}"
done
echo "All ${#TARGETS[@]} native fuzz targets passed."
