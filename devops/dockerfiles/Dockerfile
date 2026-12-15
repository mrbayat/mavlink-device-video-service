# Build context: the root of this repository (it builds without its siblings).
#
# The default images and Go proxy are the mirrors the CI runner uses, so the
# pipeline needs no build arguments. `make up` overrides them with the public
# ones (deploy/docker-compose.dev.yml).
ARG GO_IMAGE=registry.hamdocker.ir/matfa/docker-images/golang:1.25.0
ARG RUNTIME_IMAGE=registry.hamdocker.ir/matfa/docker-images/alpine:3.20-tools

FROM ${GO_IMAGE} AS builder
ARG GOPROXY=https://mirror.abrha.net/repository/go/,direct
ENV GOPROXY=${GOPROXY} CGO_ENABLED=0 GOOS=linux
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# An image is only built, and so only deployed, from code that passes its tests.
RUN go vet ./... && go test ./...
RUN go build -trimpath -ldflags="-s -w" -o /out/video-control ./cmd/video-control

FROM ${RUNTIME_IMAGE}
# The entrypoint starts as root to read the 0600 server key, then drops to
# nonroot with su-exec. wget (busybox) is used by the compose health check.
RUN command -v su-exec >/dev/null 2>&1 || apk add --no-cache su-exec
RUN adduser -D -H -u 65532 nonroot
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder /out/video-control /video-control
COPY config/video-control.local.yaml /config/video-control.yaml
COPY devops/dockerfiles/entrypoint.sh /entrypoint.sh
RUN chmod 0755 /entrypoint.sh
# The operator's switch: docker exec mavlink-device-video-control recording off
RUN printf '#!/bin/sh\nexec /video-control -config /config/video-control.yaml recording "$@"\n' > /usr/local/bin/recording \
  && chmod 0755 /usr/local/bin/recording
WORKDIR /
EXPOSE 8088 8443
ENTRYPOINT ["/entrypoint.sh"]
