#!/bin/sh
# Runs as root so it can read a 0600 server key and chown the policy volume, then drops to nonroot.
set -eu
mkdir -p /var/lib/video-control /run/certs /app
chown nonroot:nonroot /var/lib/video-control
if [ -f /certs/ca.pem ]; then
  cp /certs/ca.pem /run/certs/ca.pem
  cp /certs/server.pem /run/certs/server.pem
  cp /certs/server.key /run/certs/server.key
  chown nonroot:nonroot /run/certs/ca.pem /run/certs/server.pem /run/certs/server.key
  chmod 0444 /run/certs/ca.pem /run/certs/server.pem
  chmod 0400 /run/certs/server.key
fi
# Staging mounts .env at /app/.env (Router convention). Prefer that cwd for godotenv.
if [ -f /app/.env ]; then
  cd /app
fi
exec su-exec nonroot /video-control -config /config/video-control.yaml
