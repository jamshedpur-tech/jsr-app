module github.com/jamshedpur-tech/jsr-app/backend/services/core-api

go 1.27

require (
	github.com/google/uuid v1.6.0
	github.com/jackc/pgx/v5 v5.14.1
	github.com/jamshedpur-tech/jsr-app/backend/migrations v0.0.0
	github.com/jamshedpur-tech/jsr-app/backend/pkg v0.0.0
	github.com/nats-io/nats.go v1.56.0
	github.com/valkey-io/valkey-go v1.0.81
	google.golang.org/protobuf v1.36.12
)

replace (
	github.com/jamshedpur-tech/jsr-app/backend/migrations => ../../migrations
	github.com/jamshedpur-tech/jsr-app/backend/pkg => ../../pkg
)
