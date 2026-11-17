#!/usr/bin/env bash
# Phase 1 automatic smoke test. Exits non-zero on failure; cleans up via trap.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
COMPOSE=(docker compose -f "${ROOT}/deploy/docker-compose.dev.yml")
FFMPEG_IMAGE="${FFMPEG_IMAGE:-linuxserver/ffmpeg:7.1.1}"
VC_URL="${VC_URL:-http://127.0.0.1:8088}"
MTX_API="${MTX_API:-http://127.0.0.1:9997}"
PASS=0
FAIL=0
STARTED_COMPOSE=0

log() { printf '%s\n' "$*"; }
ok() { log "PASS: $*"; PASS=$((PASS + 1)); }
bad() { log "FAIL: $*"; FAIL=$((FAIL + 1)); }

cleanup() {
  if [[ "$STARTED_COMPOSE" -eq 1 ]]; then
    "${COMPOSE[@]}" down --remove-orphans >/dev/null 2>&1 || true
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

log "==> smoke: compose up"
export MTX_WEBRTCADDITIONALHOSTS="${MTX_WEBRTCADDITIONALHOSTS:-127.0.0.1}"
"${COMPOSE[@]}" up -d --build
STARTED_COMPOSE=1

log "==> wait for video-control /healthz"
if wait_http "${VC_URL}/healthz" "200" 90; then
  ok "video-control healthz=200"
else
  bad "video-control healthz not 200"
  "${COMPOSE[@]}" logs --tail 80 || true
  exit 1
fi

log "==> wait for MediaMTX Control API"
if wait_http "${MTX_API}/v3/paths/list" "200" 90; then
  ok "mediamtx api=200"
else
  bad "mediamtx api not ready"
  "${COMPOSE[@]}" logs mediamtx --tail 80 || true
  exit 1
fi

log "==> wait for /readyz=200"
if wait_http "${VC_URL}/readyz" "200" 30; then
  ok "readyz=200"
else
  bad "readyz not 200"
  exit 1
fi

log "==> publish synthetic H.264 via SRT to dm/smoke/cam0 (15s)"
# Join the compose network so SRT hits mediamtx:8890 without host UDP hairpin issues.
NET="$("${COMPOSE[@]}" ps -q mediamtx | xargs docker inspect -f '{{range $k,$v := .NetworkSettings.Networks}}{{$k}}{{end}}' | awk '{print $1; exit}')"
if [[ -z "$NET" ]]; then
  bad "could not resolve compose network"
  exit 1
fi

log "==> ensure ffmpeg image ${FFMPEG_IMAGE}"
docker pull "$FFMPEG_IMAGE" >/tmp/mavlink-video-smoke-pull.log 2>&1 || {
  bad "docker pull ${FFMPEG_IMAGE} failed"
  tail -n 40 /tmp/mavlink-video-smoke-pull.log || true
  exit 1
}

docker run --rm --network "$NET" --entrypoint ffmpeg "$FFMPEG_IMAGE" \
  -hide_banner -loglevel error \
  -re -f lavfi -i "testsrc=size=1280x720:rate=20" \
  -c:v libx264 -pix_fmt yuv420p -tune zerolatency -profile:v baseline -level 4.0 \
  -g 20 -keyint_min 20 -b:v 1000k \
  -an -f mpegts -t 15 \
  "srt://mediamtx:8890?streamid=publish:dm/smoke/cam0&pkt_size=1316" \
  >/tmp/mavlink-video-smoke-ffmpeg.log 2>&1 &
FFMPEG_PID=$!

# Poll streams while ffmpeg runs. video-control emits fields in fixed order
# (name, ready, tracks, bytesReceived, readers), so a path-scoped regex is safe.
ready=0
for _ in $(seq 1 60); do
  sleep 1
  body="$(curl -sf "${VC_URL}/v1/streams" || true)"
  if echo "$body" | grep -Eqi '"name":"dm/smoke/cam0","ready":true,"tracks":\[[^]]*[Hh]264[^]]*\],"bytesReceived":[1-9][0-9]*'; then
    ready=1
    break
  fi
done
wait "$FFMPEG_PID" || true

if [[ "$ready" -eq 1 ]]; then
  ok "dm/smoke/cam0 ready with H264 and bytesReceived>0"
else
  bad "dm/smoke/cam0 not ready with H264/bytes"
  log "streams: $(curl -s "${VC_URL}/v1/streams" || true)"
  log "ffmpeg log:"; tail -n 40 /tmp/mavlink-video-smoke-ffmpeg.log || true
fi

log "==> negative: publish to foo/bar must NOT become ready"
docker run --rm --network "$NET" --entrypoint ffmpeg "$FFMPEG_IMAGE" \
  -hide_banner -loglevel error \
  -re -f lavfi -i "testsrc=size=320x240:rate=10" \
  -c:v libx264 -pix_fmt yuv420p -tune zerolatency -an -f mpegts -t 5 \
  "srt://mediamtx:8890?streamid=publish:foo/bar&pkt_size=1316" \
  >/tmp/mavlink-video-smoke-neg.log 2>&1 || true
sleep 2
neg="$(curl -sf "${VC_URL}/v1/streams" || echo '{}')"
if echo "$neg" | grep -q '"name":"foo/bar"'; then
  bad "foo/bar appeared in streams (path regex failed)"
else
  ok "foo/bar rejected / not listed"
fi

log "==> readyz becomes 503 when mediamtx is stopped"
"${COMPOSE[@]}" stop mediamtx >/dev/null
sleep 2
code="$(curl -s -o /tmp/readyz.body -w '%{http_code}' "${VC_URL}/readyz" || true)"
if [[ "$code" == "503" ]]; then
  ok "readyz=503 after mediamtx stop"
else
  bad "readyz expected 503 got ${code} body=$(cat /tmp/readyz.body 2>/dev/null || true)"
fi

log "==> summary PASS=${PASS} FAIL=${FAIL}"
if [[ "$FAIL" -ne 0 ]]; then
  exit 1
fi
log "SMOKE: PASS"
exit 0
