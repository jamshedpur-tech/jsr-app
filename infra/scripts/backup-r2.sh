#!/usr/bin/env bash
set -euo pipefail
# shellcheck source=r2-common.sh
source "$(dirname "$0")/r2-common.sh"
: "${AGE_PUBLIC_KEY:?Set the offline restore identity public recipient}"

read -r day weekday < <(date -u '+%F %u')
archive="$scratch/jsr.dump.zst.age"
postgres pg_dump -U jsr -d jsr -Fc -Z0 |
    zstd -T0 -9 | age -r "$AGE_PUBLIC_KEY" > "$archive"
digest=$(sha256sum < "$archive")

publish() {
    local prefix=$1 keep=$2 key url remote
    url="s3://$bucket/$prefix/$day.dump.zst.age"
    storage s3 cp "$archive" "$url" --only-show-errors
    remote=$(storage s3 cp "$url" - --only-show-errors | sha256sum)
    [[ $remote == "$digest" ]] || { echo "Upload verification failed" >&2; exit 1; }
    echo "Verified $url ($digest)"
    # Only expire this job's dated objects after a successful round trip.
    storage s3api list-objects-v2 --bucket "$bucket" --prefix "$prefix/" \
        --query 'Contents[].Key' --output text |
        tr '\t' '\n' | LC_ALL=C sort -ru > "$scratch/keys"
    while IFS= read -r key; do
        [[ $key =~ ^$prefix/[0-9]{4}-[0-9]{2}-[0-9]{2}\.dump\.zst\.age$ ]] || continue
        if (( keep > 0 )); then
            keep=$((keep - 1))
        else
            storage s3 rm "s3://$bucket/$key" --only-show-errors
        fi
    done < "$scratch/keys"
}

publish daily 7
if [[ $weekday == 7 ]]; then
    publish weekly 4
fi
