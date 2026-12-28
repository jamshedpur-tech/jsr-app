FROM golang:1.27-alpine AS build
WORKDIR /src/services/gateway-ws
COPY pkg /src/pkg
COPY services/gateway-ws/go.mod services/gateway-ws/go.sum ./
RUN go mod download
COPY services/gateway-ws/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /app ./cmd/gateway-ws

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /app /app
ENTRYPOINT ["/app"]
