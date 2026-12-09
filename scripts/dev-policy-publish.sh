#!/usr/bin/env bash
# DEV ONLY. Publishes deploy/bench/policy-grant.json or policy-revoke.json to the
# secured compose Kafka topic with a monotonically increasing revision.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BENCH="${DEV_BENCH_OUT:-${ROOT}/deploy/bench}"
MODE="${1:-}"
TOPIC="${DEV_POLICY_TOPIC:-mavlink.router.policy.events}"
CONTAINER="${DEV_KAFKA_CONTAINER:-mavlink-video-kafka}"

if [[ "${MODE}" != "grant" && "${MODE}" != "revoke" ]]; then
  echo "usage: $0 grant|revoke" >&2
  exit 2
fi

SNAP="${BENCH}/policy-${MODE}.json"
REV_FILE="${BENCH}/revision"
if [[ ! -f "${SNAP}" ]]; then
  echo "missing ${SNAP}; run: make dev-bench-identities" >&2
  exit 1
fi
if [[ ! -f "${REV_FILE}" ]]; then
  echo "0" > "${REV_FILE}"
fi

REV="$(tr -d '[:space:]' < "${REV_FILE}")"
if [[ -z "${REV}" ]]; then
  REV=0
fi
REV=$((REV + 1))
NOW="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
PAYLOAD="$(python3 - "${SNAP}" "${REV}" "${NOW}" <<'PY'
import json, sys
path, rev, now = sys.argv[1], int(sys.argv[2]), sys.argv[3]
doc = json.load(open(path))
doc["revision"] = rev
doc["published_at"] = now
print(json.dumps(doc, separators=(",", ":")))
PY
)"

if ! docker exec -i "${CONTAINER}" /opt/kafka/bin/kafka-console-producer.sh \
  --bootstrap-server localhost:9092 \
  --producer.config /etc/kafka/client.properties \
  --topic "${TOPIC}" <<<"${PAYLOAD}" >/dev/null; then
  echo "kafka produce failed (is the secured stack up?)" >&2
  exit 1
fi

printf '%s\n' "${REV}" > "${REV_FILE}"
printf 'DEV ONLY published %s revision=%s to %s\n' "${MODE}" "${REV}" "${TOPIC}"
