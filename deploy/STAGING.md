# Video Service — staging deploy (next to the Router)

Additive and reversible. Does **not** edit or restart the Router compose.

## 1. Prerequisites

| Port | Proto | Purpose | Remap? |
|---:|---|---|---|
| 8890 | UDP | SRT ingest (Pi) | yes (clients use config) |
| 8889 | TCP | WHEP HTTPS | yes |
| 8189 | UDP | WebRTC ICE | **no** — same host port required |
| 8443 | TCP | mTLS token API | yes |
| 18088 (default) | TCP | health/ready (localhost only) | yes via `VIDEO_CONTROL_HEALTH_PORT` |
| 9997/9998 | TCP | MediaMTX API/metrics (localhost) | n/a |

- Docker network `shared_network` exists (Router already uses it).
- Registry login when pushing/pulling: `docker login registry.hamdocker.ir`
- Deploy directory on the server (sibling of the Router):  
  `/opt/mission-planner/mavlink-group/mavlink-device-video-service/`

## 1a. Normal way: the pipeline (CI/CD)

Every push to the `develop` branch on hamgit builds and deploys this service. Nothing is done by hand.

```bash
# on the Mac, in mavlink-device-video-service
git push origin main:develop
```

What the pipeline does (`devops/.gitlab-ci.yml`, same shape as the Management and Router pipelines):

1. `startup-develop`: reads the registry and server credentials from the CI variables `PRIVATE_DOCKER_REGISTRY` and `GENERAL_PROJECT_SERVER`.
2. `build-and-push-develop`: `docker build -f devops/dockerfiles/Dockerfile .` and push as `…/mavlink-device-video-control:<pipeline id>`. The build runs `go vet` and all tests; if one fails, nothing is deployed.
3. `publish-to-server-develop`: writes that image into `devops/docker-compose.yml`, copies it to the server as `docker-compose.yml` together with `config/mediamtx.staging.yml` and `config/video-control.staging.yaml`, and runs `docker compose -f docker-compose.yml up -d` in the deploy directory.

What stays by hand on the server, once: `.env` (§4, §9a) and `certs/` (§5). The pipeline never reads or changes them. A change in `.env` needs `docker compose -f docker-compose.yml up -d` on the server, or the next pipeline run.

What a run interrupts: both video containers are recreated when the image or a config file changed, so live video stops for about ten seconds. The Router, Management and MAVLink are not touched.

One-time setup of the hamgit project (copy from the Management project):

- Settings → CI/CD → General pipelines → CI/CD configuration file: `devops/.gitlab-ci.yml`
- The variables `PRIVATE_DOCKER_REGISTRY` and `GENERAL_PROJECT_SERVER` must be visible to this project (they usually come from the group).
- A runner with the tag `matfa-software-project` must be available to this project.

Rollback: on the server, put the previous tag back into `image:` in `docker-compose.yml` (`docker images | grep video-control` lists them) and run `up -d`; or revert the commit and push to `develop` again.

## 2. Manual build (fallback; Apple Silicon Mac → linux/amd64 server)

Only when the pipeline cannot be used. From `mavlink-device-video-service/` (the repository builds on its own):

```bash
TAG="$(date +%Y%m%d)-$(git rev-parse --short HEAD)"
IMAGE="registry.hamdocker.ir/matfa/docker-images/software-project/mission-planner/mavlink-group/mavlink-device-video-control:${TAG}"

docker build --platform linux/amd64 \
  -f devops/dockerfiles/Dockerfile \
  -t "${IMAGE}" \
  .
# The default base images and Go proxy are the hamdocker mirrors. For the
# public ones add:
#   --build-arg GO_IMAGE=golang:1.25 --build-arg RUNTIME_IMAGE=alpine:3.20 \
#   --build-arg GOPROXY=https://proxy.golang.org,direct
```

### Option A — push to the registry

```bash
docker login registry.hamdocker.ir
docker push "${IMAGE}"
# On the server: docker pull "${IMAGE}"
```

### Option B — save / copy / load (no registry pull on the server)

```bash
docker save "${IMAGE}" | gzip > "/tmp/video-control-${TAG}.tar.gz"
# copy the archive to the server, then:
gunzip -c "video-control-${TAG}.tar.gz" | docker load
```

MediaMTX: default image is `bluenviron/mediamtx:1.21.4`. On the Oracium server that cannot reach Docker Hub, set in `.env`:

```bash
MEDIAMTX_IMAGE=registry.hamdocker.ir/matfa/docker-images/bluenviron/mediamtx:1.21.4
```

## 3. Package and unpack the deploy files

On the Mac (from `mavlink-device-video-service/`):

```bash
make dist-staging
# → dist/video-staging-<version>.tar.gz
```

On the server:

```bash
sudo mkdir -p /opt/mission-planner/mavlink-group/mavlink-device-video-service
sudo tar -C /opt/mission-planner/mavlink-group/mavlink-device-video-service \
  --strip-components=1 -xzf video-staging-<version>.tar.gz
cd /opt/mission-planner/mavlink-group/mavlink-device-video-service
```

Layout after unpack:

```text
docker-compose.yml
.env.staging.example
STAGING.md
config/mediamtx.staging.yml
config/video-control.staging.yaml
scripts/staging-check.sh
nginx-gateway/upstreams.conf
nginx-gateway/servers.conf
```

## 4. Create `.env` (Kafka from the Router, without printing secrets)

```bash
cd /opt/mission-planner/mavlink-group/mavlink-device-video-service
cp .env.staging.example .env

# Drop placeholder Kafka lines, then append the Router's real ones (do not cat/print).
ROUTER_ENV=/opt/mission-planner/mavlink-group/mavlink-device-router-service/.env
grep -vE '^(KAFKA_BROKERS|KAFKA_USERNAME|KAFKA_PASSWORD)=' .env > .env.tmp && mv .env.tmp .env
grep -E '^(KAFKA_BROKERS|KAFKA_USERNAME|KAFKA_PASSWORD)=' "${ROUTER_ENV}" >> .env

# Manual deploy only: write the image you built into the compose file
# (the pipeline does this by itself).
#   sed -i "s|APPLICATION_IMAGE|${IMAGE}|" docker-compose.yml
# Set the public host (edit in place).
# VIDEO_PUBLIC_HOST=mavlink.router.oracium.ir
# MTX_WEBRTCADDITIONALHOSTS=mavlink.router.oracium.ir
# VIDEO_CONTROL_HEALTH_PORT=18088   # change if 18088 is also taken
# Optional mirror:
# MEDIAMTX_IMAGE=registry.hamdocker.ir/matfa/docker-images/bluenviron/mediamtx:1.21.4
```

## 5. Certificates

Copy from the Router’s `certs/` (do **not** change the Router’s files). Owner = the deploying user; modes that worked in the field:

```bash
DEPLOY_USER="$(whoami)"
mkdir -p certs
sudo cp /opt/mission-planner/mavlink-group/mavlink-device-router-service/certs/ca.pem certs/
sudo cp /opt/mission-planner/mavlink-group/mavlink-device-router-service/certs/server.pem certs/
sudo cp /opt/mission-planner/mavlink-group/mavlink-device-router-service/certs/server.key certs/
sudo chown "${DEPLOY_USER}:${DEPLOY_USER}" certs/ca.pem certs/server.pem certs/server.key
chmod 0644 certs/ca.pem certs/server.pem
chmod 0600 certs/server.key
```

- **video-control** entrypoint runs as root, copies into `/run/certs` with mode 0400 for the nonroot process.
- **MediaMTX** image reads `/certs/server.key` as root — 0600 is fine.

## 6. Nginx gateway (stream passthrough)

This deployment sits behind an nginx **stream** gateway (not HTTP TLS termination). Snippets are in `nginx-gateway/`. Replace `<APP_HOST>` with the Docker host IP/name that binds the video ports, then include both files in the gateway’s stream config and reload nginx.

Verified in the field (2026-12-09):

- SRT (UDP 8890) and WebRTC media (ICE UDP 8189) both work through this UDP proxy.
- The ICE port number must be **identical** on the gateway and the app host (8189→8189).
- The Router’s public MAVLink port on this deployment is **8086** (not 5761).

External checks from a machine that can reach the public hostname:

```bash
nc -vz mavlink.router.oracium.ir 8443
nc -vz mavlink.router.oracium.ir 8889
# WHEP without a Bearer token → 400 or 401 is healthy (TLS + listener OK):
curl -sk -o /dev/null -w '%{http_code}\n' -X POST \
  "https://mavlink.router.oracium.ir:8889/dm/staging-check/cam0/whep" \
  -H 'Content-Type: application/sdp' --data-binary $'v=0\n'
# Token without a client certificate must fail (handshake error or HTTP 4xx):
curl -sk -o /dev/null -w '%{http_code}\n' \
  "https://mavlink.router.oracium.ir:8443/v1/token"
```

## 7. Pre-flight port check, start, and staging-check

`scripts/staging-check.sh` reports clearly if a public port is already taken **before** you rely on `up`. Run it after `up`, or call the port probe yourself:

```bash
# Optional: fail fast if host ports are busy
ss -lntu | grep -E ':(8443|8889|8890|8189|18088)\s' || true

docker compose -f docker-compose.yml up -d
./scripts/staging-check.sh
```

Health URL uses the mapped host port (default **18088**):

```bash
curl -s "http://127.0.0.1:${VIDEO_CONTROL_HEALTH_PORT:-18088}/readyz" | python3 -m json.tool
```

## 8. First policy publish (mandatory when the cache is empty)

The policy topic is **not compacted**. A fresh video-control with an empty cache stays at `/readyz` `ready=false` / `reason=policy_not_loaded` until Management publishes a new snapshot. On the first real deploy the last publish was old, the topic had nothing for a new consumer group, and ready stayed false until a fresh publish.

1. In Management: ensure the DM Link + GCS Controller exist with a Connection.
2. Publish policy.
3. Confirm:

```bash
curl -s "http://127.0.0.1:${VIDEO_CONTROL_HEALTH_PORT:-18088}/readyz" | python3 -m json.tool
```

Expected (field values after the first successful publish):

```json
{
  "ready": true,
  "reason": "",
  "policy_revision": 2,
  "endpoints": 2,
  "grants": 1,
  "policy_source": "kafka"
}
```

(`policy_revision` / counts will differ; `ready` must be `true` and `policy_revision` non-zero.)

## 9. Ops

```bash
docker logs -f mavlink-device-video-control
docker compose -f docker-compose.yml restart mavlink-device-video-control
```

## 9a. Recording to MinIO

What happens: MediaMTX records every `dm/<id>/cam<N>` stream to the `video-recordings` volume as 5-minute fragmented MP4 segments. video-control (which mounts that volume read-only) uploads each finished segment to the bucket `mavlink-video-recordings`. MediaMTX deletes local segments after 2 hours by itself, uploaded or not, so the disk is bounded even when MinIO is unreachable. Nothing in the Router, Management or the devices changes.

Settings:

| What | Where | Default |
|---|---|---|
| MinIO connection | `.env`: `MINIO_ENDPOINT`, `MINIO_PORT`, `MINIO_USE_SSL`, `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY` | none (required) |
| The feature as a whole (uploads) | `recording.enabled` in `config/video-control.staging.yaml`, or `VIDEO_CONTROL_RECORDING_ENABLED` in `.env` | on |
| Switching recording off and on while running | the `recording` command, see below | on, for every DM Link |
| Bucket | `recording.bucket` | `mavlink-video-recordings` |
| Days a recording is kept | `recording.retention_days`, or `VIDEO_CONTROL_RECORDING_RETENTION_DAYS` in `.env` | 7 |
| Segment length, local keep time | `recordSegmentDuration`, `recordDeleteAfter` in `config/mediamtx.staging.yml` | 5m, 2h |

Add the MinIO lines to `.env` without printing the keys, for example from the `.env` of an application that already uses the same MinIO:

```bash
OTHER_ENV=/path/to/that/application/.env
grep -E '^MINIO_(ENDPOINT|PORT|USE_SSL|ACCESS_KEY|SECRET_KEY)=' "${OTHER_ENV}" >> .env
grep -c '^MINIO_' .env    # 5
```

The MinIO container must be reachable by name from `shared_network`. The access key needs to create the bucket (or the bucket must exist), set its lifecycle, and put/stat objects in it.

Bucket: created private when missing (no access policy is ever set). It belongs to this service: its lifecycle configuration is replaced at every start by one rule, `expire-recordings`, that deletes objects after the retention time and aborts unfinished multipart uploads after a day. Changing the retention needs only a restart of video-control.

### Switching recording off and on

On the server, at any time, without restarting anything and without interrupting live video:

```bash
docker exec mavlink-device-video-control recording status
docker exec mavlink-device-video-control recording off                 # nothing is recorded
docker exec mavlink-device-video-control recording on                  # record again
docker exec mavlink-device-video-control recording off <dm_link_id>    # only this DM Link is not recorded
docker exec mavlink-device-video-control recording on  <dm_link_id>
```

- The two switches are independent. The main switch off wins; switching it on again brings back each DM Link's own setting. A DM Link nobody has decided about is recorded.
- The setting is kept in `recording-state.json` in the `video-policy` volume, so it survives restarts, deployments and a recreated container. MediaMTX itself forgets it when it restarts; video-control puts it back within `reconcile_interval` (10 s). In those seconds MediaMTX records as its file says (everything). The same holds while video-control is down and MediaMTX restarts.
- Switching off ends the current file at that moment; it is uploaded like any other after about half a minute. Switching on starts a new file. Recordings already in MinIO are not touched.
- video-control logs every change: `recording switched path=… record=…`. MediaMTX logs one `path not found` error the first time a DM Link is switched by itself; that is the question "does this stream have its own setting yet" and is harmless.
- Exit code of the command: 0 applied; 1 saved but MediaMTX could not be told (the service keeps trying and logs `recording switch applied again`); 2 nothing changed (wrong input).
- `saved, but NOT applied: MediaMTX writes recordings to …` means MediaMTX still runs an older `mediamtx.yml` (without `pathDefaults`). Restart it once, when no flight depends on video: `docker compose -f docker-compose.yml restart mavlink-device-video-mediamtx`.

Limits: one camera per DM Link (`cam0`) can be switched by itself; the switch is not yet in Management.

Objects: `dm/<dm_link_id>/cam<N>/<YYYY-MM-DD>/<HH-MM-SS>-<microseconds>.mp4`, date and time in UTC, with metadata `stream-path` and `started-at`. Each plays on its own (VLC, browsers).

Check after `up -d`:

```bash
docker logs mavlink-device-video-control 2>&1 | grep -i recording | tail
# recording uploads enabled ... -> recording bucket ready
# about six minutes after a camera starts streaming: recording uploaded key=dm/.../cam0/...mp4
docker exec mavlink-device-video-mediamtx ls -R /recordings | head
```

Sizes: about 0.65 GB per hour and stream at 1.4 Mbit/s. Local disk: at most 2 hours of that per stream. MinIO: retention days x hours streamed.

If MinIO is down or the settings are wrong, live video is not affected: video-control logs `recording upload failed` / `recording bucket not ready` (with a growing pause between attempts) or `recording uploads disabled`, and catches up when MinIO is back, for segments not older than 2 hours.

Switching recording off: `VIDEO_CONTROL_RECORDING_ENABLED=false` in `.env` on the server and `up -d` stops the uploads at once. To also stop MediaMTX from writing local segments, set `record: false` in `config/mediamtx.staging.yml` in the repository and push to `develop` (a change made to that file on the server is overwritten by the next pipeline run). The bucket and the volume stay; remove them by hand if wanted.

## 10. Rollback

```bash
docker compose -f docker-compose.yml down
# optional: docker volume rm <project>_video-policy
```

Router compose and containers are untouched.

## 11. Troubleshooting

| Symptom | Cause | Check |
|---|---|---|
| compose: port is already allocated (8088) | Host health port clash | Set `VIDEO_CONTROL_HEALTH_PORT=18088` (or free) |
| `/readyz` policy_not_loaded | Empty cache + no Kafka history | **Publish policy from Management** (§8) |
| token 403 | Fingerprint / grant missing | Policy revision; client cert |
| SRT rejected | Auth hook deny / path regex | video-control logs; streamid form |
| WHEP 401 | Missing/invalid Bearer | Connector token fetch |
| No ICE | 8189 remapped or host SAN wrong | `VIDEO_PUBLIC_HOST`; gateway UDP 8189 |
| Cert name mismatch | SAN ≠ public host | `openssl x509 -in certs/server.pem -noout -text` |
| Kafka auth failure | Bad user/pass | Same creds as Router `.env` |
| `recording uploads disabled` in the log | A `MINIO_*` value is missing or malformed | The log line names it; `MINIO_ENDPOINT` is a host only, no `http://`, no port |
| `recording bucket not ready ... no such host` | MinIO is not on `shared_network` under that name | `docker network inspect shared_network` |
| `recording bucket not ready ... Access Denied` | The key may not create the bucket or set its lifecycle | Create the bucket by hand or widen the key's policy |
| No `recording uploaded` lines | No camera streaming, or less than about 6 minutes since it started | `docker exec mavlink-device-video-mediamtx ls -R /recordings` |
