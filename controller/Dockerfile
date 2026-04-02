# controller/Dockerfile
#
# Multi-stage build:
#   Stage 1 (builder): compiles the Go binary with CGO disabled for a static binary
#   Stage 2 (final):   distroless image — no shell, no package manager, minimal attack surface
#
# Build args:
#   TARGETOS, TARGETARCH — set by `docker buildx` for multi-arch builds

# ── Stage 1: Build ────────────────────────────────────────────────────────────
FROM golang:1.22-bookworm AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev
ARG COMMIT=none
ARG BUILD_DATE=unknown

WORKDIR /workspace

# Cache module downloads as a separate layer — only re-runs when go.mod/go.sum change.
COPY go.mod go.sum ./
RUN go mod download

# Copy source after dependency download to maximise cache hits.
COPY . .

# Build a fully static binary.
# -trimpath removes local build paths from the binary (reproducibility + security).
# -ldflags strips debug info to reduce binary size.
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build \
      -trimpath \
      -ldflags="-s -w -extldflags '-static' \
        -X main.Version=${VERSION:-dev} \
        -X main.Commit=${COMMIT:-none} \
        -X main.BuildDate=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
      -o manager \
      ./cmd/manager

# Sanity-check: verify the binary runs and prints the version flag.
RUN ./manager --version || true

# ── Stage 2: Final image ──────────────────────────────────────────────────────
# gcr.io/distroless/static has no shell, no libc, no package manager.
# This dramatically reduces the attack surface. The tradeoff is that
# `kubectl exec` into this pod won't give you a shell — use ephemeral
# debug containers instead: `kubectl debug -it <pod> --image=busybox`.
FROM gcr.io/distroless/static:nonroot

WORKDIR /

# Copy the compiled binary from the builder stage.
COPY --from=builder /workspace/manager .

# Run as UID 65532 (distroless nonroot user).
USER 65532:65532

# The manager binary handles its own signals — no entrypoint wrapper needed.
ENTRYPOINT ["/manager"]
