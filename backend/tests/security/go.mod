module github.com/jamshedpur-tech/jsr-app/backend/tests/security

go 1.27.0

// The suite builds and attacks the real service binaries. Tool directives
// keep the replaced service modules in the build list so `go build` of their
// cmd packages resolves to the local source trees below.
tool (
	github.com/jamshedpur-tech/jsr-app/backend/services/core-api/cmd/core-api
	github.com/jamshedpur-tech/jsr-app/backend/services/gateway-ws/cmd/gateway-ws
	github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/cmd/media-worker
)

require (
	aidanwoods.dev/go-paseto v1.6.0
	github.com/coder/websocket v1.8.17
	github.com/jackc/pgx/v5 v5.14.1
	github.com/jamshedpur-tech/jsr-app/backend/pkg v0.0.0
	github.com/nats-io/nats.go v1.56.0
	github.com/valkey-io/valkey-go v1.0.81
	google.golang.org/protobuf v1.36.12
)

require (
	aidanwoods.dev/go-result v0.3.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/jamshedpur-tech/jsr-app/backend/migrations v0.0.0 // indirect
	github.com/jamshedpur-tech/jsr-app/backend/services/core-api v0.0.0 // indirect
	github.com/jamshedpur-tech/jsr-app/backend/services/gateway-ws v0.0.0 // indirect
	github.com/jamshedpur-tech/jsr-app/backend/services/media-worker v0.0.0 // indirect
	github.com/klauspost/compress v1.20.4 // indirect
	github.com/mfridman/interpolate v0.2.0 // indirect
	github.com/nats-io/nkeys v0.4.16 // indirect
	github.com/nats-io/nuid v1.0.1 // indirect
	github.com/pressly/goose/v3 v3.30.2 // indirect
	go.uber.org/multierr v1.11.0 // indirect
	golang.org/x/crypto v0.58.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace (
	// core-api's own replace for migrations does not apply to dependents.
	github.com/jamshedpur-tech/jsr-app/backend/migrations => ../../migrations
	github.com/jamshedpur-tech/jsr-app/backend/pkg => ../../pkg
	github.com/jamshedpur-tech/jsr-app/backend/services/core-api => ../../services/core-api
	github.com/jamshedpur-tech/jsr-app/backend/services/gateway-ws => ../../services/gateway-ws
	github.com/jamshedpur-tech/jsr-app/backend/services/media-worker => ../../services/media-worker
)
