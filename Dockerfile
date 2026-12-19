# VibeWarden Dockerfile — multi-stage build
#
# Stage 1: build the binary using the official Go image.
# Stage 2: copy the binary into a minimal distroless image for the runtime.
#
# This image is used in the Docker Compose dev environment. Production images
# are built by CI and published to the container registry.

# ---------------------------------------------------------------------------
# Stage 1: builder
# ---------------------------------------------------------------------------
FROM golang:1.27.5-alpine AS builder

# Install git so `go mod download` can fetch VCS-based modules.
RUN apk add --no-cache git ca-certificates

WORKDIR /src

# Copy dependency manifests first to leverage layer caching.
COPY go.mod go.sum ./
RUN go mod download

# Copy the rest of the source and build.
COPY . .

# Build flags:
#   -trimpath   — removes local file-system paths from stack traces
#   CGO_ENABLED=0 — fully static binary, no libc dependency
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags "-X main.version=${VERSION} -s -w" \
    -o /vibewarden \
    ./cmd/vibewarden

# ---------------------------------------------------------------------------
# Stage 2: runtime
# ---------------------------------------------------------------------------
# Alpine provides wget for Docker healthchecks while remaining lightweight.
FROM alpine:3.25

# `apk upgrade` pulls the latest patch versions of the base packages so the
# shipped image picks up CVE fixes released after the alpine base tag was
# cut. libcrypto3/libssl3 are upgraded to >=3.5.7-r0 to close
# CVE-2026-45447 (OpenSSL heap use-after-free in PKCS7_verify). The explicit
# version floor also busts any stale `apk upgrade` build-cache layer that
# predates the fix, so Trivy image scans stay green. Without this the image
# keeps the tag-time versions indefinitely, which Trivy flags.
RUN apk upgrade --no-cache \
    && apk add --no-cache ca-certificates wget \
       "libcrypto3>=3.5.7-r0" "libssl3>=3.5.7-r0"

# Copy the statically linked binary.
COPY --from=builder /vibewarden /vibewarden

# Non-root runtime account (ADR-117). uid/gid 10001 is above the conventional
# host-user range, so it will not silently collide with a host account on a
# bind mount, and it matches the one explicit choice #1646 made for the
# examples.
#
# /root stays the home directory and keeps holding the cert storage, with only
# its owner changed. That looks odd and is deliberate: cfg.TLS.StoragePath
# defaults to /root/.local/share/caddy and existing compose files mount the
# vibewarden-data volume there. Renaming the path would make an old compose
# file mount the volume where the new binary no longer writes — certs silently
# lost on every recreate plus repeated ACME issuance. Do not "tidy" this.
#
# ENV HOME is explicit rather than inherited from /etc/passwd: a compose
# `user: "10001:10001"` override bypasses the passwd lookup, which would leave
# HOME=/ and make caddy.AppDataDir() fall back to ./caddy — certs written into
# the rootfs. WORKDIR stays / so that `-v ./vibewarden.yaml:/vibewarden.yaml:ro`
# keeps resolving via the cwd-relative config search path.
RUN addgroup -g 10001 -S vibewarden \
    && adduser -u 10001 -S -G vibewarden -h /root -s /sbin/nologin vibewarden \
    && mkdir -p /root/.local/share/caddy /root/.config/caddy /.vibewarden \
    && chown -R 10001:10001 /root /.vibewarden \
    && chmod 700 /root /root/.local/share/caddy /.vibewarden
ENV HOME=/root

# VibeWarden listens on 8080 by default.
EXPOSE 8080

# Numeric, not the account name: `docker inspect --format '{{.Config.User}}'`
# then reports 10001:10001, and Kubernetes runAsNonRoot can verify it (it
# cannot resolve names).
USER 10001:10001

ENTRYPOINT ["/vibewarden"]
CMD ["serve"]
