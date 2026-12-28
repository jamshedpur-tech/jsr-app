# syntax=docker/dockerfile:1
#
# Build context: backend/ (see .github/workflows/release.yml)
#   docker build -f services/notify-worker/Dockerfile backend/
#
# Cross-compiles on the build host (no QEMU for the Go toolchain) and ships a
# static binary at /app on distroless nonroot. Compose runs `/app healthcheck`.

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS=linux
ARG TARGETARCH=arm64
# notify-worker builds as a standalone module; backend/go.work is not needed.
ENV GOWORK=off CGO_ENABLED=0 GOFLAGS=-trimpath
WORKDIR /src

# Dependency layer: only module files, so source edits keep the cache.
COPY pkg/go.mod pkg/go.sum ./pkg/
COPY services/notify-worker/go.mod services/notify-worker/go.sum ./services/notify-worker/
RUN --mount=type=cache,target=/go/pkg/mod \
    cd services/notify-worker && go mod download

COPY pkg/ ./pkg/
COPY services/notify-worker/ ./services/notify-worker/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    cd services/notify-worker && \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -ldflags="-s -w" -o /out/app ./cmd/notify-worker

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/app /app
USER nonroot:nonroot
ENV PORT=8083
EXPOSE 8083
HEALTHCHECK --interval=10s --timeout=3s --start-period=15s --retries=5 CMD ["/app", "healthcheck"]
ENTRYPOINT ["/app"]
