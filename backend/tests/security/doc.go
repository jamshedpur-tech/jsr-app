// Package security is the automated security and abuse verification suite
// for jamshedpur.tech (task T5.3).
//
// The tests carry the "security" build tag. Run them with
//
//	GOWORK=off go test -tags=security -race -v ./...
//
// Checks that only need pkg/ run everywhere. The end-to-end checks build the
// real core-api, gateway-ws and media-worker binaries, start them against a
// disposable PostgreSQL, NATS JetStream and Valkey, and attack them over
// HTTP and WebSocket. They are skipped unless JSR_SECURITY_DATABASE_URL,
// JSR_SECURITY_NATS_URL and JSR_SECURITY_VALKEY_ADDR are set. See README.md.
package security
