#!/usr/bin/env bash
# Phase 6a secured smoke. PASS/FAIL summary. Needs Docker.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
COMPOSE=(docker compose -f "${ROOT}/deploy/docker-compose.dev.yml")
ROUTER="${ROUTER_SERVICE:-$(cd "${ROOT}/../mavlink-device-router-service" && pwd)}"
FFMPEG_IMAGE="${FFMPEG_IMAGE:-linuxserver/ffmpeg:7.1.1}"
VC_URL="${VC_URL:-http://127.0.0.1:8088}"
TOKEN_URL="${TOKEN_URL:-https://localhost:8443}"
MTX_API="${MTX_API:-http://127.0.0.1:9997}"
WHEP_URL="${WHEP_URL:-http://127.0.0.1:8889}"
DM_ID="11111111-1111-4111-8111-111111111111"
GCS1="22222222-2222-4222-8222-222222222222"
GCS2="33333333-3333-4333-8333-333333333333"
READER_ID="44444444-4444-4444-8444-444444444444"
PASS=0
FAIL=0
STARTED_COMPOSE=0
SMOKE_DIR=""

log() { printf '%s\n' "$*"; }
ok() { log "PASS: $*"; PASS=$((PASS + 1)); }
bad() { log "FAIL: $*"; FAIL=$((FAIL + 1)); }

cleanup() {
  if [[ "$STARTED_COMPOSE" -eq 1 ]]; then
    "${COMPOSE[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
  fi
  if [[ -n "${SMOKE_DIR}" && -d "${SMOKE_DIR}" ]]; then
    rm -rf "${SMOKE_DIR}"
  fi
}
trap cleanup EXIT INT TERM

wait_http() {
  local url="$1" want="$2" secs="${3:-60}"
  local i=0 code
  while [[ $i -lt $secs ]]; do
    code="$(curl -s -o /dev/null -w '%{http_code}' "$url" || true)"
    if [[ "$code" == "$want" ]]; then
      return 0
    fi
    sleep 1
    i=$((i + 1))
  done
  return 1
}

produce() {
  local payload="$1"
  local i
  for i in $(seq 1 30); do
    if printf '%s\n' "$payload" | docker exec -i mavlink-video-kafka /opt/kafka/bin/kafka-console-producer.sh \
      --bootstrap-server localhost:9092 \
      --producer.config /etc/kafka/client.properties \
      --topic mavlink.router.policy.events >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  return 1
}

issue_client() {
  local id="$1" role="$2" out="$3"
  (
    cd "${ROUTER}"
    go run ./cmd/devcert client --ca "${ROOT}/deploy/certs/ca" --id "${id}" --role "${role}" --out "${out}"
  )
}

token_code() {
  local cert_dir="$1" payload="$2" body_file="$3"
  curl -sS --max-time 15 \
    --cacert "${ROOT}/deploy/certs/ca/ca.pem" \
    --cert "${cert_dir}/client.pem" \
    --key "${cert_dir}/client.key" \
    -o "${body_file}" -w '%{http_code}' \
    -H 'Content-Type: application/json' \
    -d "${payload}" \
    "${TOKEN_URL}/v1/token" || true
}

json_token() {
  python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["token"])' "$1"
}

log "==> certs and client identities"
"${ROOT}/scripts/gen-dev-certs.sh"
SMOKE_DIR="$(mktemp -d /tmp/mavlink-video-smoke.XXXXXX)"
DM_FP="$(issue_client "${DM_ID}" dm_link "${SMOKE_DIR}/dm")"
GCS1_FP="$(issue_client "${GCS1}" gcs "${SMOKE_DIR}/gcs1")"
GCS2_FP="$(issue_client "${GCS2}" gcs "${SMOKE_DIR}/gcs2")"
PATH0="dm/${DM_ID}/cam0"

log "==> compose up (fresh volumes)"
export MTX_WEBRTCADDITIONALHOSTS="${MTX_WEBRTCADDITIONALHOSTS:-127.0.0.1}"
STARTED_COMPOSE=1
"${COMPOSE[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
"${COMPOSE[@]}" up -d --build

if wait_http "${VC_URL}/healthz" "200" 120; then
  ok "healthz=200"
else
  bad "healthz not 200"
  "${COMPOSE[@]}" logs --tail 80 || true
  exit 1
fi

code="$(curl -s -o /tmp/vc-readyz.json -w '%{http_code}' "${VC_URL}/readyz" || true)"
if [[ "$code" == "503" ]] && grep -q 'policy_not_loaded' /tmp/vc-readyz.json; then
  ok "readyz=503 policy_not_loaded before snapshot"
else
  bad "readyz before policy expected 503 policy_not_loaded got ${code} $(cat /tmp/vc-readyz.json 2>/dev/null || true)"
fi

REV1="$(cat <<EOF
{"event_type":"router.policy.published","revision":1,"published_at":"2026-12-09T00:00:00Z","router_config":{"dm_link":[{"id":"${DM_ID}","fingerprint":"${DM_FP}"}],"gcs_controller":[{"id":"${GCS1}","fingerprint":"${GCS1_FP}"},{"id":"${GCS2}","fingerprint":"${GCS2_FP}"}],"connections":[{"dm_link":"${DM_ID}","gcs":"${GCS1}","mode":"full-duplex"}]}}
EOF
)"
if produce "${REV1}"; then
  ok "published revision 1"
else
  bad "kafka produce failed"
  "${COMPOSE[@]}" logs kafka video-control --tail 80 || true
  exit 1
fi

if wait_http "${VC_URL}/readyz" "200" 40; then
  ok "readyz=200 after policy"
else
  bad "readyz did not become 200"
  "${COMPOSE[@]}" logs video-control --tail 80 || true
  exit 1
fi

log "==> mTLS token"
pub_payload="{\"action\":\"publish\",\"path\":\"${PATH0}\"}"
read_payload="{\"action\":\"read\",\"path\":\"${PATH0}\"}"
code="$(token_code "${SMOKE_DIR}/dm" "${pub_payload}" /tmp/vc-token-dm.json)"
if [[ "$code" == "200" ]]; then
  ok "dm_link publish own path=200"
  DM_TOKEN="$(json_token /tmp/vc-token-dm.json)"
else
  bad "dm_link publish own path got ${code} $(cat /tmp/vc-token-dm.json 2>/dev/null || true)"
  DM_TOKEN=""
fi
code="$(token_code "${SMOKE_DIR}/dm" "{\"action\":\"publish\",\"path\":\"dm/${GCS1}/cam0\"}" /tmp/vc-token-other.json)"
if [[ "$code" == "403" ]]; then
  ok "dm_link publish other path=403"
else
  bad "dm_link other path got ${code}"
fi
code="$(token_code "${SMOKE_DIR}/gcs1" "${read_payload}" /tmp/vc-token-gcs1.json)"
if [[ "$code" == "200" ]]; then
  ok "gcs-1 read=200"
  GCS_TOKEN="$(json_token /tmp/vc-token-gcs1.json)"
else
  bad "gcs-1 read got ${code} $(cat /tmp/vc-token-gcs1.json 2>/dev/null || true)"
  GCS_TOKEN=""
fi
code="$(token_code "${SMOKE_DIR}/gcs2" "${read_payload}" /tmp/vc-token-gcs2.json)"
if [[ "$code" == "403" ]]; then
  ok "gcs-2 read=403"
else
  bad "gcs-2 read got ${code}"
fi
if curl -sS --max-time 10 --cacert "${ROOT}/deploy/certs/ca/ca.pem" -o /dev/null -H 'Content-Type: application/json' -d "${pub_payload}" "${TOKEN_URL}/v1/token"; then
  bad "token request without a client cert succeeded"
else
  ok "no client cert rejected by TLS"
fi

if [[ -z "${DM_TOKEN}" || -z "${GCS_TOKEN}" ]]; then
  bad "skipping media checks; tokens missing"
  log "==> summary PASS=${PASS} FAIL=${FAIL}"
  exit 1
fi

log "==> SRT publish"
NET="$("${COMPOSE[@]}" ps -q mediamtx | xargs docker inspect -f '{{range $k,$v := .NetworkSettings.Networks}}{{$k}}{{end}}' | awk '{print $1; exit}')"
docker pull "$FFMPEG_IMAGE" >/tmp/mavlink-video-smoke-pull.log 2>&1 || {
  bad "docker pull ${FFMPEG_IMAGE} failed"
  exit 1
}
docker run --rm --network "$NET" --entrypoint ffmpeg "$FFMPEG_IMAGE" \
  -hide_banner -loglevel error \
  -re -f lavfi -i "testsrc=size=640x360:rate=15" \
  -c:v libx264 -pix_fmt yuv420p -tune zerolatency -profile:v baseline -an -f mpegts -t 12 \
  "srt://mediamtx:8890?streamid=publish:${PATH0}:token:${DM_TOKEN}&pkt_size=1316" \
  >/tmp/mavlink-video-smoke-ffmpeg.log 2>&1 &
FFMPEG_PID=$!
ready=0
for _ in $(seq 1 40); do
  sleep 1
  body="$(curl -sf "${VC_URL}/v1/streams" || true)"
  if echo "$body" | grep -Eq "\"name\":\"${PATH0}\",\"ready\":true"; then
    ready=1
    break
  fi
done
wait "$FFMPEG_PID" || true
if [[ "$ready" -eq 1 ]]; then
  ok "SRT publish with dm_link token became ready"
else
  bad "SRT publish with token did not become ready"
  log "streams: $(curl -s "${VC_URL}/v1/streams" || true)"
  tail -n 30 /tmp/mavlink-video-smoke-ffmpeg.log || true
fi

docker run --rm --network "$NET" --entrypoint ffmpeg "$FFMPEG_IMAGE" \
  -hide_banner -loglevel error \
  -re -f lavfi -i "testsrc=size=320x240:rate=10" \
  -c:v libx264 -pix_fmt yuv420p -tune zerolatency -an -f mpegts -t 4 \
  "srt://mediamtx:8890?streamid=publish:dm/${DM_ID}/cam1&pkt_size=1316" \
  >/tmp/mavlink-video-smoke-notoken.log 2>&1 || true
sleep 2
if curl -sf "${VC_URL}/v1/streams" | grep -q "\"name\":\"dm/${DM_ID}/cam1\""; then
  bad "SRT without a token was accepted"
else
  ok "SRT without a token rejected"
fi

docker run --rm --network "$NET" --entrypoint ffmpeg "$FFMPEG_IMAGE" \
  -hide_banner -loglevel error \
  -re -f lavfi -i "testsrc=size=320x240:rate=10" \
  -c:v libx264 -pix_fmt yuv420p -tune zerolatency -an -f mpegts -t 4 \
  "srt://mediamtx:8890?streamid=publish:dm/${DM_ID}/cam2:token:${GCS_TOKEN}&pkt_size=1316" \
  >/tmp/mavlink-video-smoke-readtok.log 2>&1 || true
sleep 2
if curl -sf "${VC_URL}/v1/streams" | grep -q "\"name\":\"dm/${DM_ID}/cam2\""; then
  bad "SRT publish with a read token was accepted"
else
  ok "SRT publish with a read token rejected"
fi

log "==> WHEP auth outcome"
whep_code="$(curl -s -o /tmp/vc-whep-none.txt -w '%{http_code}' -X POST "${WHEP_URL}/${PATH0}/whep" -H 'Content-Type: application/sdp' --data 'v=0' || true)"
if [[ "$whep_code" == "401" || "$whep_code" == "403" ]]; then
  ok "WHEP without token=${whep_code}"
else
  bad "WHEP without token got ${whep_code}"
fi
whep_code="$(curl -s -o /tmp/vc-whep-tok.txt -w '%{http_code}' -X POST "${WHEP_URL}/${PATH0}/whep" -H 'Content-Type: application/sdp' -H "Authorization: Bearer ${GCS_TOKEN}" --data 'v=0' || true)"
if [[ "$whep_code" == "401" || "$whep_code" == "403" ]]; then
  bad "WHEP with gcs-1 token rejected ${whep_code}"
else
  ok "WHEP with gcs-1 token accepted by auth (http ${whep_code})"
fi

log "==> policy revoke kicks a tracked reader (fake session id via auth hook)"
auth_body="$(python3 -c 'import json,sys; print(json.dumps({"user":"gcs","password":"","token":sys.argv[1],"ip":"127.0.0.1","action":"read","path":sys.argv[2],"protocol":"webrtc","id":sys.argv[3],"query":"","userAgent":"smoke"}))' "${GCS_TOKEN}" "${PATH0}" "${READER_ID}")"
auth_code="$(curl -s -o /tmp/vc-auth.json -w '%{http_code}' -X POST "${VC_URL}/v1/auth" -H 'Content-Type: application/json' -d "${auth_body}" || true)"
if [[ "$auth_code" != "200" ]]; then
  bad "auth hook did not track reader (${auth_code})"
else
  REV2="$(cat <<EOF
{"event_type":"router.policy.published","revision":2,"published_at":"2026-12-09T00:00:01Z","router_config":{"dm_link":[{"id":"${DM_ID}","fingerprint":"${DM_FP}"}],"gcs_controller":[{"id":"${GCS1}","fingerprint":"${GCS1_FP}"},{"id":"${GCS2}","fingerprint":"${GCS2_FP}"}],"connections":[]}}
EOF
)"
  if ! produce "${REV2}"; then
    bad "revision 2 produce failed"
  else
    kicked=0
    for _ in $(seq 1 8); do
      if docker logs mavlink-video-control 2>&1 | grep "${READER_ID}" | grep -q '"msg":"kicked"'; then
        kicked=1
        break
      fi
      sleep 1
    done
    if [[ "$kicked" -eq 1 ]]; then
      ok "tracked reader kicked within 5s (MediaMTX had no real session; kick target was the auth-hook id)"
    else
      bad "reader was not kicked"
      docker logs mavlink-video-control --tail 40 || true
    fi
  fi
fi

log "==> restart video-control restores policy without a new publish"
"${COMPOSE[@]}" stop kafka >/dev/null
"${COMPOSE[@]}" restart video-control >/dev/null
if wait_http "${VC_URL}/readyz" "200" 40; then
  ok "readyz=200 after restart from cache (kafka stopped)"
else
  bad "readyz not 200 after restart $(curl -s "${VC_URL}/readyz" || true)"
  docker logs mavlink-video-control --tail 40 || true
fi

log "==> summary PASS=${PASS} FAIL=${FAIL}"
if [[ "$FAIL" -ne 0 ]]; then
  exit 1
fi
log "SMOKE: PASS"
exit 0
