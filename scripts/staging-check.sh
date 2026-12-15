#!/usr/bin/env bash
# Run on the server after: docker compose -f docker-compose.yml up -d
# PASS/FAIL summary; exit non-zero on any FAIL. Never prints secrets or tokens.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# Prefer deploy/ when the operator copied compose next to certs there.
if [[ -f "${ROOT}/devops/docker-compose.yml" && -d "${ROOT}/deploy/certs" ]]; then
  DEPLOY="${ROOT}/deploy"
elif [[ -f "${ROOT}/docker-compose.yml" || -f "${ROOT}/docker-compose.staging.yml" ]]; then
  DEPLOY="${ROOT}"
else
  DEPLOY="${ROOT}/deploy"
fi

ENV_FILE="${STAGING_ENV_FILE:-${DEPLOY}/.env}"
PUBLIC_HOST="${VIDEO_PUBLIC_HOST:-}"
HEALTH_PORT="${VIDEO_CONTROL_HEALTH_PORT:-18088}"
PASS=0
FAIL=0

log() { printf '%s\n' "$*"; }
ok() { log "PASS: $*"; PASS=$((PASS + 1)); }
bad() { log "FAIL: $*"; FAIL=$((FAIL + 1)); }

port_in_use() {
  local port="$1"
  if command -v ss >/dev/null 2>&1; then
    ss -lntu 2>/dev/null | grep -E ":${port}\s" >/dev/null && return 0
  fi
  if command -v lsof >/dev/null 2>&1; then
    lsof -nP -iTCP:"${port}" -sTCP:LISTEN >/dev/null 2>&1 && return 0
    lsof -nP -iUDP:"${port}" >/dev/null 2>&1 && return 0
  fi
  return 1
}

if [[ -f "${ENV_FILE}" ]]; then
  # shellcheck disable=SC1090
  set -a
  # shellcheck disable=SC1090
  source <(grep -E '^(VIDEO_PUBLIC_HOST|MTX_WEBRTCADDITIONALHOSTS|KAFKA_BROKERS|VIDEO_CONTROL_HEALTH_PORT)=' "${ENV_FILE}" | sed 's/\r$//' || true)
  set +a
  PUBLIC_HOST="${VIDEO_PUBLIC_HOST:-${MTX_WEBRTCADDITIONALHOSTS:-${PUBLIC_HOST}}}"
  HEALTH_PORT="${VIDEO_CONTROL_HEALTH_PORT:-${HEALTH_PORT}}"
fi
PUBLIC_HOST="${PUBLIC_HOST:-mavlink.router.oracium.ir}"
HEALTH_PORT="${HEALTH_PORT:-18088}"

log "==> staging-check (deploy=${DEPLOY} host=${PUBLIC_HOST} health_port=${HEALTH_PORT})"

# 0. Host port occupancy (report clearly before relying on compose up)
PUBLIC_PORTS=(8443 8889 8890 8189)
CONTROL_UP=0
MTX_UP=0
if docker inspect -f '{{.State.Running}}' mavlink-device-video-control 2>/dev/null | grep -q true; then
  CONTROL_UP=1
fi
if docker inspect -f '{{.State.Running}}' mavlink-device-video-mediamtx 2>/dev/null | grep -q true; then
  MTX_UP=1
fi

if [[ "${CONTROL_UP}" -eq 0 && "${MTX_UP}" -eq 0 ]]; then
  log "==> pre-up port probe (containers not running yet)"
  for p in "${PUBLIC_PORTS[@]}"; do
    if port_in_use "$p"; then
      bad "host port ${p} already taken — free it or remap clients before docker compose up"
    else
      ok "host port ${p} free"
    fi
  done
  if port_in_use "${HEALTH_PORT}"; then
    bad "health host port ${HEALTH_PORT} already taken — set VIDEO_CONTROL_HEALTH_PORT to a free port"
  else
    ok "health host port ${HEALTH_PORT} free"
  fi
  log "==> summary PASS=${PASS} FAIL=${FAIL} (pre-up only; start compose then re-run)"
  if [[ "${FAIL}" -gt 0 ]]; then
    exit 1
  fi
  exit 0
fi

# 1. Containers
for c in mavlink-device-video-control mavlink-device-video-mediamtx; do
  if docker inspect -f '{{.State.Running}}' "$c" 2>/dev/null | grep -q true; then
    ok "container $c running"
  else
    bad "container $c not running"
  fi
done

# 2. /readyz (host-mapped health port)
READY_JSON="$(curl -sf --max-time 5 "http://127.0.0.1:${HEALTH_PORT}/readyz" 2>/dev/null || true)"
if [[ -n "${READY_JSON}" ]] && echo "${READY_JSON}" | grep -q '"ready":true'; then
  REV="$(echo "${READY_JSON}" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("policy_revision",""))' 2>/dev/null || true)"
  ok "/readyz ready policy_revision=${REV}"
elif [[ -n "${READY_JSON}" ]]; then
  REASON="$(echo "${READY_JSON}" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("reason",""))' 2>/dev/null || true)"
  bad "/readyz not ready reason=${REASON:-unknown} (publish policy from Management if policy_not_loaded)"
else
  bad "/readyz unreachable on 127.0.0.1:${HEALTH_PORT}"
fi

# 3. Public ports listening (host)
check_listen() {
  local port="$1" proto="$2"
  if command -v ss >/dev/null 2>&1; then
    if ss -lntu 2>/dev/null | grep -E ":${port}\s" >/dev/null; then
      ok "port ${port}/${proto} listening"
      return
    fi
  fi
  if docker port mavlink-device-video-mediamtx 2>/dev/null | grep -q "${port}"; then
    ok "port ${port}/${proto} published (docker)"
    return
  fi
  if docker port mavlink-device-video-control 2>/dev/null | grep -q "${port}"; then
    ok "port ${port}/${proto} published (docker)"
    return
  fi
  bad "port ${port}/${proto} not found listening"
}
check_listen 8890 udp
check_listen 8889 tcp
check_listen 8189 udp
check_listen 8443 tcp

# 4. Certificate SAN
CERT="${DEPLOY}/certs/server.pem"
if [[ -f "${CERT}" ]]; then
  if openssl x509 -in "${CERT}" -noout -text 2>/dev/null | grep -i "DNS:${PUBLIC_HOST}\|DNS:.*${PUBLIC_HOST}\|IP Address:${PUBLIC_HOST}" >/dev/null \
    || openssl x509 -in "${CERT}" -noout -text 2>/dev/null | grep -F "${PUBLIC_HOST}" >/dev/null; then
    ok "server.pem SAN/name contains ${PUBLIC_HOST}"
  else
    bad "server.pem does not mention ${PUBLIC_HOST}"
  fi
else
  bad "missing ${CERT}"
fi

# 5. Token TLS without client cert must be refused
CODE="$(curl -sk --max-time 5 -o /dev/null -w '%{http_code}' "https://127.0.0.1:8443/v1/token" 2>/dev/null || true)"
if [[ -z "${CODE}" || "${CODE}" == "000" ]]; then
  ok "token :8443 refuses unauthenticated TLS client (handshake fail)"
elif [[ "${CODE}" =~ ^4 ]]; then
  ok "token :8443 HTTP ${CODE} without client cert"
else
  bad "token :8443 unexpected HTTP ${CODE} without client cert"
fi

# 6. WHEP over HTTPS without token → 401
WHEP_CODE="$(curl -sk --max-time 5 -o /dev/null -w '%{http_code}' \
  -X POST "https://127.0.0.1:8889/dm/staging-check/cam0/whep" \
  -H 'Content-Type: application/sdp' --data-binary $'v=0\n' 2>/dev/null || true)"
if [[ "${WHEP_CODE}" == "401" || "${WHEP_CODE}" == "403" || "${WHEP_CODE}" == "400" ]]; then
  ok "WHEP HTTPS without token → ${WHEP_CODE}"
else
  bad "WHEP HTTPS without token → ${WHEP_CODE:-unreachable} (want 400/401/403)"
fi

# 7. Kafka / policy consumer hint from readyz
if [[ -n "${READY_JSON}" ]]; then
  SRC="$(echo "${READY_JSON}" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("policy_source",""))' 2>/dev/null || true)"
  if [[ "${SRC}" == "kafka" || "${SRC}" == "cache" ]]; then
    ok "policy_source=${SRC} (video-control reached Kafka or loaded cache)"
  else
    bad "policy_source empty — Kafka auth or topic empty? check video-control logs"
  fi
fi

log "==> summary PASS=${PASS} FAIL=${FAIL}"
if [[ "${FAIL}" -gt 0 ]]; then
  exit 1
fi
exit 0
