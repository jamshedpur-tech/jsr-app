# Security & abuse verification suite (T5.3)

Black-box attacks against the real `core-api`, `gateway-ws` and `media-worker`
binaries, plus in-process checks of `pkg/auth` and `pkg/httpx`. Results are
recorded in [`docs/qa/security-report.md`](../../../docs/qa/security-report.md).

```sh
cd backend/tests/security
GOWORK=off go vet -tags=security ./...
GOWORK=off go test -tags=security -race -v ./...
```

Without infrastructure only the in-process checks run; the end-to-end checks
skip. To run everything, point the suite at **disposable** services:

| Variable | Example | Notes |
|---|---|---|
| `JSR_SECURITY_DATABASE_URL` | `postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable` | Role must be allowed to `CREATE DATABASE`. Two databases are created and dropped per run. |
| `JSR_SECURITY_NATS_URL` | `nats://127.0.0.1:4222` | JetStream enabled. |
| `JSR_SECURITY_VALKEY_ADDR` | `127.0.0.1:6379` | The suite deletes only the rate-limit keys of its own 127.0.0.x source addresses and test e-mails. |
| `JSR_SECURITY_REQUIRE_STACK` | `1` | Fail instead of skip when the variables above are unset (CI). |

The dev Compose override (`infra/docker-compose.dev.yml`) publishes Postgres,
NATS and Valkey on `127.0.0.1:5432`, `:4222` and `:6379`; use a throwaway
Compose project, not one holding data you need.

## How the stack is wired

- The three services are built from the replaced local modules (`tool`
  directives in `go.mod`), with `-race` when the suite runs with `-race`. A
  `WARNING: DATA RACE` in any service log, or a non-zero exit after SIGTERM,
  fails the run.
- Two `core-api` instances run: `APP_ENV=dev` and `APP_ENV=prod`, each on its
  own database. The prod instance has a Resend API key; `HTTPS_PROXY` and
  `SSL_CERT_FILE` route its `https://api.resend.com` call to an in-process
  fake behind a private CA, so the prod OTP success path runs offline. The
  proxy refuses and records every other destination.
- `media-worker` talks to an in-memory path-style S3 fake. The suite back-dates
  `media_objects.created_at` past the 60-second presigned-PUT window and
  publishes `jsr.media.verify` jobs itself.
- Each test sends from its own loopback source address (`127.0.0.10`,
  `.20`, ...) because `core-api` keys rate limits on the client IP.

Linux routes all of `127.0.0.0/8` to loopback. On macOS add aliases first,
for example `sudo ifconfig lo0 alias 127.0.0.10 up`.
