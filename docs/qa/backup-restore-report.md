# T5.4 full-stack and restore drill

Both runners exited successfully. Integration took 35.071 seconds and backup through restore took 22.658 seconds. All 28 rows across the five tables matched by count and SHA-256.

Ran on 2026-12-29 UTC, Linux amd64, from base `155bec9` with the T5.4 tests.
Docker Engine 29.8.2, Compose 5.6.0, Go 1.27.1, age 1.2.1, Zstd 1.5.7 and AWS CLI 2.23.6 were installed on the VM.

## Reproduction

Run these commands sequentially from the repository root with the dev loopback ports free.
Each runner builds the service binaries from source, uses the repository MinIO Dockerfile and starts a unique Compose project with fresh volumes. Cleanup removes the project, volumes, temporary service images and scratch directory. The Go runner sets `GOWORK=off` for the standalone module and runs `go vet` before the race-enabled test.

```bash
time backend/tests/integration/run.sh
time tests/backup/run_backup_restore_drill.sh
```

**JetStream configuration.** Both runners used the stock `infra/nats.conf` through the base and dev Compose files. Both NATS startup logs confirmed that the server loaded `/etc/nats/nats.conf` and reported `Max Storage: 2.00 GB`. The three streams reserve 1,344 MiB in total, within the new `max_file_store: 2GB` limit. The stock `max_memory_store: 96MB` remained in effect.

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
sha256:13b168dd8d0a77fcdf293040096f9e6b4d57ce071a2b8b4f1fc389530221b004
sha256:438b2b91e4a2f41244cb8e5196cc36e68b51ed0b0e133dbeb3e47e4232e109bf
sha256:54cb58d2abeb4617b5ff5edd15ea2d1d8846d25f29f1375e88e6f35fc5a029ad
sha256:42cdc08fc4dc9cd601fef2b147efa8159cf7e8e02e20af28bd10e29084501d9a
sha256:57501dea1c35728dabb97bec06cf8b6cb1edfdb41d60f9a97492a1ce9b0dba5a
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
--- PASS: TestFullStack (5.41s)
PASS
ok  	github.com/jamshedpur-tech/jsr-app/backend/tests/integration	6.433s

real	0m35.071s
user	0m6.125s
sys	0m2.908s
~~~

### Encrypted backup and restore

~~~text
sha256:605defc96316b31e86d4bc07018691579c2cca44368f8304a0d324912fa66686
sha256:bd55516c2aaa099fda67c975356081004150b68a2d7e5fb6fa30914893ed943f
Added `dev` successfully.
Bucket created successfully `dev/jsr-media`.
Bucket created successfully `dev/jsr-backups`.
INSERT 0 1
INSERT 0 1
INSERT 0 2
UPDATE 1
Before backup
users|2|7d95d95d88056b6f8ce4f462295f3db74c4ad119872315029cb3758fe625f8f3
communities|3|fb99ceddd68fbed6b798f0fec460a1bc545cbff4fce72f3fe7e8911d123ec5fe
channels|14|837eaec516d21b60f2956e269f30266016a87164e2cc20c7abaeeebdaa008fad
messages|5|c889e7ca24aa19dd9fe47099f6f802f1456285834e8d6d785987ac6a490a9ee8
memberships|4|f192651bb2405f9539dc56507081198c28c54521c2f32f3999ba7bc5e7de9598
Verified s3://jsr-backups/daily/2026-12-29.dump.zst.age (0d937a447ad2a90638b755de48be51cfcf4510db24c38a972c477ef28c5d7ed1  -)
Dropping isolated jsr database
ANALYZE
 current_database | pg_database_size
------------------+------------------
 jsr              |         11559439
(1 row)

Verified restore into jsr
After restore
users|2|7d95d95d88056b6f8ce4f462295f3db74c4ad119872315029cb3758fe625f8f3
communities|3|fb99ceddd68fbed6b798f0fec460a1bc545cbff4fce72f3fe7e8911d123ec5fe
channels|14|837eaec516d21b60f2956e269f30266016a87164e2cc20c7abaeeebdaa008fad
messages|5|c889e7ca24aa19dd9fe47099f6f802f1456285834e8d6d785987ac6a490a9ee8
memberships|4|f192651bb2405f9539dc56507081198c28c54521c2f32f3999ba7bc5e7de9598
PASS: 5/5 tables identical (row counts and SHA-256)

real	0m22.658s
user	0m3.316s
sys	0m1.611s
~~~
