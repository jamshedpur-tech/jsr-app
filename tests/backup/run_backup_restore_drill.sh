#!/usr/bin/env bash
set -euo pipefail
umask 077
source "$(dirname "$0")/../../backend/tests/integration/stack.sh"
for tool in age age-keygen aws zstd; do command -v "$tool" >/dev/null; done
export AGE_IDENTITY_FILE="$scratch/identity"
age-keygen -o "$AGE_IDENTITY_FILE" 2>"$scratch/keygen.log"
AGE_PUBLIC_KEY=$(age-keygen -y "$AGE_IDENTITY_FILE")
export AGE_PUBLIC_KEY BACKUP_ENDPOINT="$MINIO_PUBLIC_ENDPOINT"
export AWS_ACCESS_KEY_ID=localdev AWS_SECRET_ACCESS_KEY=localdev AWS_DEFAULT_REGION=us-east-1
unset AWS_SESSION_TOKEN AWS_PROFILE
export AWS_CONFIG_FILE=/dev/null AWS_SHARED_CREDENTIALS_FILE=/dev/null

# core-api applies embedded Goose migrations and city fixtures to a fresh volume.
start_stack core-api
compose stop core-api
sql() {
    compose exec -T postgres psql -X -U jsr -d jsr -v ON_ERROR_STOP=1 -At "$@"
}
sql <<'SQL'
INSERT INTO users (id,handle,display_name,email) VALUES (42,'drill','Restore drill','drill@example.invalid');
INSERT INTO memberships (community_id,user_id) VALUES (10,42);
INSERT INTO messages (id,channel_id,author_id,client_nonce,body)
SELECT id,102,42,gen_random_uuid(),'Restore check ' || id
FROM (VALUES ((2678400000::bigint << 22)-1), (2678400000::bigint << 22)) AS boundary(id);
UPDATE channels SET last_message_id=(SELECT max(id) FROM messages WHERE channel_id=102) WHERE id=102;
SQL
snapshot() {
    local table
    for table in users communities channels messages memberships; do
        sql -c "SELECT '$table', count(*),
            encode(sha256(convert_to(string_agg(row_data, E'\\n' ORDER BY row_data COLLATE \"C\"), 'UTF8')), 'hex')
            FROM (SELECT to_jsonb(t)::text AS row_data FROM $table t) rows HAVING count(*) > 0"
    done
}
snapshot > "$scratch/before"
test "$(wc -l < "$scratch/before")" -eq 5
echo 'Before backup'
cat "$scratch/before"
"$root/infra/scripts/backup-r2.sh" | tee "$scratch/backup.log"
key=$(sed -n 's|^Verified s3://jsr-backups/\(daily/[^ ]*\) .*|\1|p' "$scratch/backup.log")
[[ $key =~ ^daily/[0-9]{4}-[0-9]{2}-[0-9]{2}\.dump\.zst\.age$ ]]
echo 'Dropping isolated jsr database'
compose exec -T postgres dropdb -U jsr jsr
# restore-r2 creates the database from template0 and refuses existing targets.
"$root/infra/scripts/restore-r2.sh" "$key" jsr
snapshot > "$scratch/after"
echo 'After restore'
cat "$scratch/after"
diff -u "$scratch/before" "$scratch/after"
echo 'PASS: 5/5 tables identical (row counts and SHA-256)'
