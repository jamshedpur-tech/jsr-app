# Build the community server and bucket initializer together for local dev/CI.
FROM golang:1.27.5-alpine AS build
ENV CGO_ENABLED=0
RUN go install github.com/minio/minio@v0.0.0-20260212201848-7aac2a2c5b7c && \
    go install github.com/minio/mc@v0.0.0-20251106162529-77f82e18b540

FROM alpine:3
COPY --from=build /go/bin/ /usr/local/bin/
ENTRYPOINT ["minio"]
