FROM golang:1.27-alpine AS build
WORKDIR /src
COPY pkg ./pkg
COPY migrations ./migrations
COPY services/core-api ./services/core-api
RUN go work init ./pkg ./migrations ./services/core-api && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /app ./services/core-api/cmd/core-api

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /app /app
EXPOSE 8080
ENTRYPOINT ["/app"]
