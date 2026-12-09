#!/usr/bin/env bash
# Issues a dev CA and a video-control server certificate with the Router devcert tool.
# Client certificates are created by the smoke test. Nothing here is committed.
#
# Usage:
#   ./scripts/gen-dev-certs.sh           # secured compose server certs under deploy/certs/
#   ./scripts/gen-dev-certs.sh bench     # DEV ONLY Phase 6b bench identities under deploy/bench/
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ROUTER="${ROUTER_SERVICE:-$(cd "${ROOT}/../mavlink-device-router-service" && pwd)}"
OUT="${ROOT}/deploy/certs"
MODE="${1:-}"

if [[ "${MODE}" == "bench" ]]; then
  echo "DEV ONLY: generating Phase 6b bench identities"
  (
    cd "${ROOT}"
    go run ./cmd/dev-bench-identities
  )
  exit 0
fi

if [[ -n "${MODE}" ]]; then
  echo "usage: $0 [bench]" >&2
  exit 2
fi

if [[ -f "${OUT}/server/server.key" && -f "${OUT}/ca/ca.pem" && "${FORCE:-0}" != "1" ]]; then
  printf 'dev certs present at %s (FORCE=1 to regenerate)\n' "${OUT}"
  exit 0
fi

rm -rf "${OUT}/ca" "${OUT}/server"
mkdir -p "${OUT}"
(
  cd "${ROUTER}"
  go run ./cmd/devcert init-ca --out "${OUT}/ca"
  go run ./cmd/devcert server --ca "${OUT}/ca" --dns localhost --out "${OUT}/server"
)
chmod 0644 "${OUT}/ca/ca.pem" "${OUT}/server/server.pem" "${OUT}/server/server.key" || true
printf 'wrote %s (CA 24h, server leaf 4h — Router devcert lifetimes)\n' "${OUT}"
