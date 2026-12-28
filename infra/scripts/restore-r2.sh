#!/usr/bin/env bash
set -euo pipefail
# shellcheck source=r2-common.sh
source "$(dirname "$0")/r2-common.sh"
: "${AGE_IDENTITY_FILE:?Provide a path to the private age identity}"
key=${1:?Usage: restore-r2.sh daily/YYYY-MM-DD.dump.zst.age NEW_DATABASE}
target=${2:?Provide a new database name}
[[ $key =~ ^(daily|weekly)/[0-9]{4}-[0-9]{2}-[0-9]{2}\.dump\.zst\.age$ ]] || exit 2
[[ $target =~ ^[a-z][a-z0-9_]{0,62}$ ]] || exit 2

# Finish age authentication and zstd verification before touching PostgreSQL.
storage s3 cp "s3://$bucket/$key" - --only-show-errors |
    age -d -i "$AGE_IDENTITY_FILE" | zstd -d > "$scratch/jsr.dump"
postgres pg_restore --list < "$scratch/jsr.dump" > /dev/null
# Refuse to replace any existing database, including the live database.
postgres createdb -U jsr -T template0 "$target"
postgres pg_restore -U jsr -d "$target" --exit-on-error --single-transaction < "$scratch/jsr.dump"
postgres pg_amcheck -U jsr --install-missing --heapallindexed "$target"
postgres psql -X -U jsr -d "$target" -v ON_ERROR_STOP=1 \
    -c 'ANALYZE' -c 'SELECT current_database(), pg_database_size(current_database());'
echo "Verified restore into $target"
