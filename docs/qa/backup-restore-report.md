# T5.4 full-stack and restore drill

Both runners exited successfully. Integration took 25.872 seconds and backup through restore took 18.478 seconds. All 28 rows across the five tables matched by count and SHA-256.

Ran on 2026-12-29 UTC, Linux amd64, from base `9a77be8` with the T5.4 tests.
Docker Engine 29.8.2, Compose 5.6.0, Go 1.27.1, age 1.2.1, Zstd 1.5.7 and AWS CLI 2.23.6 were installed on the VM.

## Reproduction

Run these commands sequentially from the repository root with the dev loopback ports free.
Each runner builds the service binaries from source, uses the repository MinIO Dockerfile and starts a unique Compose project with fresh volumes. Cleanup removes the project, volumes, temporary service images and scratch directory. The Go runner sets `GOWORK=off` for the standalone module and runs `go vet` before the race-enabled test.

```bash
time backend/tests/integration/run.sh
time tests/backup/run_backup_restore_drill.sh
```

**JetStream configuration finding.** The first startup with the stock dev configuration failed to keep core-api running. The three stream reservations in `backend/pkg/natsub/streams.go` total 1,344 MiB, exceeding the 1 GB file limit in `infra/nats.conf`. Both runners use a test-only Compose override that starts JetStream with its default disk limit on the disposable volume. These results do not validate the stock storage limit.

## Integration coverage

Core-api applied embedded Goose migrations on startup. The test reapplied them, checked the seeded messages and verified physical routing on both sides of the February 2026 Snowflake boundary. Both OTP accounts bootstrapped with Zstd and joined community 20. The test checked one stored row per retried nonce, outbox publication, binary delivery to the second account and ordered sync after disconnect.

The test waited for gateway presence and notify-worker acknowledgements before checking the dev FCM logs. It deleted the disconnected peer's Valkey key to simulate lease expiry. For media, it advanced the pending rows past the PUT window and published upload confirmations directly to JetStream. The live worker verified a WebP and rejected a spoof. The run did not wait for natural expiry or contact external email, FCM or R2 services.

## Restore coverage

After core-api seeded the database, the drill stopped the writer and added a user, membership and two messages spanning the partition boundary. For each table it counted rows and hashed the UTF-8 bytes of newline-separated full JSONB rows sorted under the C collation. The messages query included all partitions.

The repository backup script streamed a custom-format dump through Zstd and age and verified the ciphertext after download from MinIO. Only then did the drill drop its own `jsr` database. The repository restore script authenticated and decompressed the archive, created a fresh database from template0, ran pg_restore, pg_amcheck and ANALYZE. The final diff compared both counts and digests. The ephemeral age identity was removed during cleanup.

## Captured results

The following blocks show runner stdout and Bash timings. Docker progress on stderr is omitted. Wall times include setup and teardown with warm build caches.

### Integration suite

~~~text
sha256:ae771e3a90cf3638e29a89081f5b909b7491d202d3a3fd504dab60c2cc262ca8
sha256:dd0ae7351f402e7f727f8d1409f541263e47191aa4e60516fc7727c72fca07a1
sha256:fe0ccbf1963c3a22ec7fe2b5a6f5d74f1e88328da64d6b81a96537f4d4078b76
sha256:55bd8a2bc58412951e2e02f311b2f6ccb5ac6cf4f176e8ee0718ea9b3667a41e
sha256:73ae17a7ed20ab0c6cf31f0aaddefb071c5c66060ff145b4e65579f58f291dc1
Added `dev` successfully.
Bucket created successfully `dev/jsr-media`.
Bucket created successfully `dev/jsr-backups`.
=== RUN   TestEmbeddedMigrationsAndPartitions
--- PASS: TestEmbeddedMigrationsAndPartitions (0.02s)
=== RUN   TestFullStack
    e2e_test.go:157: OTP, Zstd bootstrap, join and device registration passed
    e2e_test.go:245: idempotent retry, outbox, binary MessageCreated and online suppression passed
    e2e_test.go:265: exclusive sync and one coalesced offline push for two mentions passed
    e2e_test.go:335: presign, conditional WebP PUT, replay rejection and magic-byte acceptance/rejection passed
--- PASS: TestFullStack (5.45s)
PASS
ok  	github.com/jamshedpur-tech/jsr-app/backend/tests/integration	6.485s

real	0m25.872s
user	0m5.093s
sys	0m1.433s
~~~

### Encrypted backup and restore

~~~text
sha256:d78448bdc90a84e85e8c89fad0d55cfaa79ebecd67cf2cc225f2a7eedcaa21be
sha256:fdcb801f8fee00857d886cd2cfbf8b6a29bb78e071642b21ccb9055ccecacfe0
Added `dev` successfully.
Bucket created successfully `dev/jsr-media`.
Bucket created successfully `dev/jsr-backups`.
INSERT 0 1
INSERT 0 1
INSERT 0 2
UPDATE 1
Before backup
users|2|748c04d8cfa79e1f410adfcf22e618fab67c38c97b88a2217d6b110a9d7115c3
communities|3|7ed9368f43b26fcd50260173ba7d0bd1ea10161989ded9dead12b739fd7dafea
channels|14|837eaec516d21b60f2956e269f30266016a87164e2cc20c7abaeeebdaa008fad
messages|5|d397fe1224e1c747dbb2eebe90d9d2ee830653b7eacbff524ad0063e6110283a
memberships|4|c608ac070c94d3831fd574a2eb25b16ba80c6d735c895e43c0f7820d5fed09fc
Verified s3://jsr-backups/daily/2026-12-29.dump.zst.age (1a9adb9cbc63d702b45b4eda20337fdde050075b075f116abb06a41fc603fa69  -)
Dropping isolated jsr database
ANALYZE
 current_database | pg_database_size
------------------+------------------
 jsr              |         11559439
(1 row)

Verified restore into jsr
After restore
users|2|748c04d8cfa79e1f410adfcf22e618fab67c38c97b88a2217d6b110a9d7115c3
communities|3|7ed9368f43b26fcd50260173ba7d0bd1ea10161989ded9dead12b739fd7dafea
channels|14|837eaec516d21b60f2956e269f30266016a87164e2cc20c7abaeeebdaa008fad
messages|5|d397fe1224e1c747dbb2eebe90d9d2ee830653b7eacbff524ad0063e6110283a
memberships|4|c608ac070c94d3831fd574a2eb25b16ba80c6d735c895e43c0f7820d5fed09fc
PASS: 5/5 tables identical (row counts and SHA-256)

real	0m18.478s
user	0m3.113s
sys	0m0.898s
~~~
