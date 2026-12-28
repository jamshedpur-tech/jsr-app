# Media worker

Use the backend directory as the Docker build context. For standalone Go commands
set `GOWORK=off` until this module is registered in the parent workspace.

Configure `DATABASE_URL`, `NATS_URL`, `PASETO_PUBLIC_KEY` (hex),
`R2_ENDPOINT`, `R2_BUCKET`, `R2_ACCESS_KEY_ID` and `R2_SECRET_ACCESS_KEY`.
The default port is 8082. The container supports `/app healthcheck`.

- Set `R2_PUBLIC_ENDPOINT` to the client-facing S3 endpoint when it differs
  from the internal endpoint. The client must preserve the signed host.
- Set `R2_PUBLIC_BASE_URL` to the bucket's public delivery URL, including any
  prefix. The fallback uses the upload bucket URL. Private buckets require
  a separate public delivery configuration for anonymous reads.
- `R2_FORCE_PATH_STYLE` defaults to true. Set false for virtual hosting.
  `R2_REGION` defaults to auto for R2 and us-east-1 otherwise.
- `REAPER_INTERVAL` accepts a positive Go duration and defaults to 10m.

Send a Bearer-authenticated `jsr.v1.PresignMediaRequest` to
`POST /v1/media/presign`. PUT the bytes with the exact declared `Content-Type`
and `Content-Length` and the required header `If-None-Match: *`. The signature
binds all three headers. A second PUT cannot replace an existing object.
For browser clients, allow `If-None-Match` in the bucket CORS policy.

After upload, the confirming service must publish a binary
`jsr.v1.Attachment` with `object_key` to `jsr.media.verify`. The worker uses
the MIME type stored in PostgreSQL. It defers early jobs until the 60-second
PUT window closes. A 404 leaves the row unverified so the orphan reaper can
remove late uploads once the row is over one hour old. Magic checks identify
file signatures only. Serve uploads from an isolated origin and gate access
on verification where needed.

Run `GOWORK=off go test -race -cover ./...` here. To include integration tests,
set `MEDIA_INTEGRATION=1` and configure an **isolated disposable** JetStream,
migrated PostgreSQL database with user ID 1, and MinIO bucket. The test
consumes verification jobs and runs a real orphan sweep.
