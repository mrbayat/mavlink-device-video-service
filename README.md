# mavlink-device-video-service

Video Service for the MAVLink router group. MediaMTX carries SRT ingest and WebRTC egress. `video-control` is the authorization sidecar: it consumes the Router policy snapshot, issues short-lived opaque tokens over mTLS, and answers MediaMTX's HTTP auth hook.

Phase 1 anonymous access is still available as the open stack until Phase 6b teaches the Agent and Connector to fetch tokens.

## Auth model

Trust is the existing Router CA and client certificates. There is no new identity system.

1. Management publishes `router.policy.published` on Kafka topic `mavlink.router.policy.events`.
2. `video-control` keeps the newest snapshot in memory and in an on-disk cache. A lower revision never replaces a higher one.
3. Until a snapshot is loaded, token requests return **503** `policy_not_loaded` and `/readyz` returns **503** with that reason. The auth hook denies every publish and read.
4. A DM Link may `publish` only to `dm/<its own id>/camN`. A GCS may `read` only when the snapshot has a `full-duplex` connection to that DM Link.
5. Tokens are 32 random bytes, base64url (no padding), TTL 60s by default, not single-use, valid only for the action and path they were issued for. They are memory-only and are never logged.
6. On each MediaMTX auth-hook connect, after the token lookup, `video-control` re-runs the same `DecideToken` rules against the **current** snapshot (and denies when no policy is loaded). A token issued before a revocation cannot open a new session.
7. On each allowed connect, `video-control` remembers the MediaMTX session `id`. A newer snapshot re-checks those sessions and kicks any that are no longer allowed (immediate; no grace). A reconcile loop also kicks publish/read sessions it does not know (for example after a restart). Tracked sessions missing from Control API lists are kept for 15s so a just-authorized connect is not treated as unknown before MediaMTX lists it.

`api`, `metrics`, and `pprof` do not go through the hook (`authHTTPExclude` in `config/mediamtx.yml`). Those ports stay on `127.0.0.1`.

Panel/browser viewer tokens are not in this phase (Phase 8). SRT passphrase and TLS for WHEP are not in this phase.

## Credential encoding (Phase 6b)

Token request (mTLS, TLS 1.3, client cert required):

```http
POST /v1/token
Content-Type: application/json

{"action":"publish"|"read","path":"dm/<dm_link_id>/cam<N>"}
```

`200`:

```json
{"token":"<base64url>","expires_at":"<RFC3339>"}
```

`400` malformed, `403` `{"error":"denied"}` (the reason is only in the log), `503` when policy is not loaded or the token map is full.

**SRT publish.** Exact streamid form (the user field is the literal `token`; the auth hook ignores `user` and reads the secret from `password`, falling back only when MediaMTX put it in `token`):

```text
srt://<host>:8890?streamid=publish:<path>:token:<token>&pkt_size=1316
```

Example: `streamid=publish:dm/<dm_link_id>/cam<N>:token:<token>`.

**WHEP read.** Send the token as a bearer token. MediaMTX delivers it as the JSON field `token`.

```http
POST /dm/<dm_link_id>/cam<N>/whep
Authorization: Bearer <token>
Content-Type: application/sdp
```

Only `protocol=srt` + `action=publish` and `protocol=webrtc` + `action=read` are allowed, and the token's action and path must match the request. Anything else is denied.

## Ports

| Port | Proto | Exposed to | Purpose |
|---|---|---|---|
| **8890** | UDP | host | SRT ingest |
| **8889** | TCP | host | WebRTC / WHEP HTTP |
| **8189** | UDP | host | WebRTC ICE |
| **8443** | TCP | host | mTLS **only** `POST /v1/token` (secured stack) |
| **8088** | TCP | **127.0.0.1** | **only** `/healthz`, `/readyz`, `/v1/streams`, `POST /v1/auth` |
| **9997** | TCP | **127.0.0.1** | MediaMTX Control API |
| **9998** | TCP | **127.0.0.1** | MediaMTX metrics |
| **9092** | TCP | compose network only | dev Kafka (not published; host 9092 is often already the Router broker) |

Secured dev certificates are written to `deploy/certs/` by the Router `devcert` tool (`scripts/gen-dev-certs.sh`). That directory is gitignored. The CA lasts 24h and the server leaf 4h; regenerate with `FORCE=1 ./scripts/gen-dev-certs.sh`. The server certificate SAN is `localhost`, so token clients on the host use `https://localhost:8443`.

## Run

Secured (Kafka + mTLS + MediaMTX HTTP auth):

```bash
export MTX_WEBRTCADDITIONALHOSTS="$(ipconfig getifaddr en0)"
make up
make smoke
make down
```

Open Phase 1 bench (anonymous publish/read, `config/mediamtx.dev-open.yml`). Do not run this at the same time as the secured stack; they share the host media ports.

```bash
make up-open
make smoke-open
```

Open SRT publish still uses no credentials:

```text
publish:dm/<dm_link_id>/cam0
```

Unit tests:

```bash
make test
make vet
```

## DEV ONLY — Phase 6b bench identities

```bash
# Optional: DEV_SERVER_NAMES=localhost,192.168.1.10 DEV_CERT_DAYS=7
make dev-bench-identities
# with secured stack up:
make dev-policy-grant
make dev-policy-revoke
```

Writes gitignored `deploy/bench/` (CA, multi-SAN server cert, `dm_link` / `gcs_granted` / `gcs_denied` client dirs with `ca.pem`/`client.pem`/`client.key`, plus `policy-grant.json` / `policy-revoke.json`). Reuses `scripts/gen-dev-certs.sh bench` → `cmd/dev-bench-identities`.

## Path policy

Only `^dm/[A-Za-z0-9_-]{1,64}/cam[0-9]{1,2}$` is accepted. There is no `all_others` path. `overridePublisher` is left at the MediaMTX 1.21.4 default (`yes`): a second publisher on the same path replaces the first.

MediaMTX image: **`bluenviron/mediamtx:1.21.4`**.

## Recording

MediaMTX records each stream to a local volume as 5-minute fragmented MP4 segments; video-control uploads finished segments to a private MinIO bucket and MinIO deletes them after `recording.retention_days` (default 7). Local segments are deleted by MediaMTX after 2 hours, so the disk is bounded and an object store outage only delays uploads. Live video does not depend on any of it. Settings, object layout and checks: `deploy/STAGING.md` §9a. Code: `internal/recording`.

Recording can be switched off and on while running, for everything or for one DM Link, with `docker exec mavlink-device-video-control recording on|off [dm_link_id]` (`deploy/STAGING.md` §9a; code: `internal/recording/control.go`, `cmd/video-control/recording_cmd.go`).

Not built yet: the same switch from Management, recording events on Kafka, and listing/playback through Management.

## Not in this phase

- Agent and Connector fetching tokens (Phase 6b)
- Panel viewer tokens (Phase 8)
- SRT passphrase, presence, recording events and playback
