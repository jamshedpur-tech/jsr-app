module github.com/jamshedpur-tech/jsr-app/backend/services/gateway-ws

go 1.27

require (
	github.com/coder/websocket v1.8.17
	github.com/jamshedpur-tech/jsr-app/backend/pkg v0.0.0
	github.com/nats-io/nats.go v1.56.0
	github.com/valkey-io/valkey-go v1.0.81
	google.golang.org/protobuf v1.36.12
)

require (
	aidanwoods.dev/go-paseto v1.6.0 // indirect
	aidanwoods.dev/go-result v0.3.1 // indirect
	github.com/klauspost/compress v1.20.4 // indirect
	github.com/nats-io/nkeys v0.4.16 // indirect
	github.com/nats-io/nuid v1.0.1 // indirect
	golang.org/x/crypto v0.57.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

replace github.com/jamshedpur-tech/jsr-app/backend/pkg => ../../pkg
