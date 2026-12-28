# Build context: backend/
FROM golang:1.27-alpine AS build
WORKDIR /src/services/media-worker
ENV GOWORK=off CGO_ENABLED=0
COPY pkg /src/pkg
COPY services/media-worker/go.mod services/media-worker/go.sum ./
RUN go mod download
COPY services/media-worker/ ./
RUN go build -trimpath -ldflags="-s -w" -o /app ./cmd/media-worker

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /app /app
EXPOSE 8082
ENTRYPOINT ["/app"]
