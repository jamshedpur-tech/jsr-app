#!/usr/bin/env bash
# Build the Steel City OLED raster tile set for Jamshedpur and publish it to Cloudflare R2.
#
#   1. pmtiles extract: cut the Jamshedpur box out of a daily Protomaps planet build (range
#      requests only, ~3 MB at z15).
#   2. tileserver-gl renders style/steel-city-oled.json to 512 px WebP tiles (256 dp @2x).
#   3. Upload to s3://$R2_BUCKET/$TILE_VERSION/{z}/{x}/{y}.webp with
#      "Cache-Control: public, max-age=31536000, immutable", then write manifest.json (short TTL).
#
# Required:  TILE_VERSION (v1, v2, ...; a published version is never overwritten unless FORCE=1)
# Upload:    R2_ENDPOINT (https://<account>.r2.cloudflarestorage.com or MinIO URL),
#            AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY  (R2 token scoped to the tiles bucket)
# Optional:  R2_BUCKET=jsr-tiles  MIN_ZOOM=10  MAX_ZOOM=16  PROTOMAPS_BUILD=YYYYMMDD (default latest)
#            UPLOADER=aws|rclone  DRY_RUN=1 (render only)  FORCE=1  RENDER_JOBS=8  WORK_DIR=<dir>
#
# Needs: bash, curl, python3, docker, and aws CLI v2 or rclone. Map data © OpenStreetMap
# contributors (ODbL); the attribution is shown in the app on every map.
set -euo pipefail
umask 022

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

: "${TILE_VERSION:?Set TILE_VERSION, for example v1}"
[[ $TILE_VERSION =~ ^v[0-9]{1,4}$ ]] || { echo "TILE_VERSION must look like v1, v2, ..." >&2; exit 2; }
MIN_ZOOM=${MIN_ZOOM:-10}
MAX_ZOOM=${MAX_ZOOM:-16}
[[ $MIN_ZOOM =~ ^[0-9]+$ && $MAX_ZOOM =~ ^[0-9]+$ ]] && ((MIN_ZOOM <= MAX_ZOOM && MAX_ZOOM <= 17)) ||
    { echo "Need 0 <= MIN_ZOOM <= MAX_ZOOM <= 17" >&2; exit 2; }
R2_BUCKET=${R2_BUCKET:-jsr-tiles}
UPLOADER=${UPLOADER:-aws}
DRY_RUN=${DRY_RUN:-0}
FORCE=${FORCE:-0}
RENDER_JOBS=${RENDER_JOBS:-8}
BBOX="86.05,22.65,86.38,22.92" # west,south,east,north: JamshedpurBounds in the app.
# Protomaps planet builds stop at z15; tileserver-gl overzooms the vectors for z16/z17.
EXTRACT_MAXZOOM=$((MAX_ZOOM < 15 ? MAX_ZOOM : 15))

PMTILES_VERSION=1.31.2
TILESERVER_IMAGE=maptiler/tileserver-gl:v5.8.0
FONTS_REPO=https://github.com/protomaps/basemaps-assets.git
FONTS_COMMIT=028c18f713baecad011301ff7a69acc39bcc2ae7
IMMUTABLE="public, max-age=31536000, immutable"

if [[ $DRY_RUN != 1 ]]; then
    : "${R2_ENDPOINT:?Set R2_ENDPOINT (or DRY_RUN=1)}"
    : "${AWS_ACCESS_KEY_ID:?Missing R2 access key}"
    : "${AWS_SECRET_ACCESS_KEY:?Missing R2 secret}"
    export AWS_DEFAULT_REGION="${AWS_DEFAULT_REGION:-auto}" AWS_PAGER=""
    export AWS_REQUEST_CHECKSUM_CALCULATION=when_required
fi

work=${WORK_DIR:-$(mktemp -d)}
mkdir -p "$work"/{bin,data,fonts,styles,out}
container=""
cleanup() {
    if [[ -n $container ]]; then docker rm -f "$container" >/dev/null 2>&1 || true; fi
    if [[ -z ${WORK_DIR:-} ]]; then rm -rf -- "$work"; fi
}
trap cleanup EXIT
log() { printf '==> %s\n' "$*"; }

install_pmtiles() {
    if command -v pmtiles >/dev/null 2>&1; then echo pmtiles; return; fi
    local arch sha
    case $(uname -m) in
        x86_64) arch=x86_64 sha=3ed7dbf4ec2e6dfe5e25b6f70d1ffc932729f93c86db353bf514dd71010a312f ;;
        aarch64 | arm64) arch=arm64 sha=f8bd47e7ea866863489cad588fbaf2f31f42e5821f7a03f009b3769f05801cb1 ;;
        *) echo "Unsupported architecture $(uname -m)" >&2; exit 1 ;;
    esac
    local tgz="$work/bin/pmtiles.tgz"
    curl -fsSL --retry 3 -o "$tgz" \
        "https://github.com/protomaps/go-pmtiles/releases/download/v${PMTILES_VERSION}/go-pmtiles_${PMTILES_VERSION}_Linux_${arch}.tar.gz"
    echo "$sha  $tgz" | sha256sum -c --quiet - >&2
    tar -xzf "$tgz" -C "$work/bin" pmtiles
    echo "$work/bin/pmtiles"
}

latest_build() {
    curl -fsSL --retry 3 https://build-metadata.protomaps.dev/builds.json |
        python3 -c 'import json,sys; print(json.load(sys.stdin)[-1]["key"].removesuffix(".pmtiles"))'
}

# ---- 1. Extract -------------------------------------------------------------------------------
pmtiles=$(install_pmtiles)
build=${PROTOMAPS_BUILD:-$(latest_build)}
[[ $build =~ ^[0-9]{8}$ ]] || { echo "PROTOMAPS_BUILD must be YYYYMMDD, got '$build'" >&2; exit 2; }
log "Extracting Protomaps build $build, bbox $BBOX, maxzoom $EXTRACT_MAXZOOM"
"$pmtiles" extract "https://build.protomaps.com/${build}.pmtiles" "$work/data/jsr.pmtiles" \
    --bbox="$BBOX" --maxzoom="$EXTRACT_MAXZOOM" --download-threads=4

# ---- 2. Render ------------------------------------------------------------------------------
log "Fetching fonts (basemaps-assets@${FONTS_COMMIT:0:7})"
git -c advice.detachedHead=false clone -q --filter=blob:none --no-checkout "$FONTS_REPO" "$work/assets"
git -C "$work/assets" sparse-checkout set --no-cone '/fonts/Noto Sans Regular/' '/fonts/Noto Sans Medium/' '/fonts/Noto Sans Italic/'
git -C "$work/assets" checkout -q "$FONTS_COMMIT"
cp -R "$work/assets/fonts/." "$work/fonts/"

cp "$here/style/steel-city-oled.json" "$work/styles/steel-city-oled.json"
cat > "$work/config.json" <<'JSON'
{
  "options": {
    "paths": { "root": "/data", "fonts": "fonts", "styles": "styles", "pmtiles": "data" },
    "formatOptions": { "webp": { "quality": 82 } },
    "maxScaleFactor": 2,
    "serveAllFonts": true
  },
  "styles": { "steel-city-oled": { "style": "steel-city-oled.json" } },
  "data": { "jsr": { "pmtiles": "jsr.pmtiles" } }
}
JSON

log "Starting $TILESERVER_IMAGE"
container=$(docker run -d --rm -p 127.0.0.1:8080:8080 -v "$work:/data:ro" "$TILESERVER_IMAGE" --config /data/config.json)
for _ in $(seq 1 60); do
    curl -fs -o /dev/null http://127.0.0.1:8080/styles/steel-city-oled/style.json && break
    sleep 2
done
curl -fs -o /dev/null http://127.0.0.1:8080/styles/steel-city-oled/style.json ||
    { docker logs "$container" >&2; echo "tileserver-gl did not start" >&2; exit 1; }

# The tile list uses the same math as generate_dev_tiles.py and WebMercatorTest
# (z10=4, z11=9, z12=20, z13=64, z14=240, z15=868, z16=3294, z17=12947).
python3 - "$MIN_ZOOM" "$MAX_ZOOM" > "$work/tiles.txt" <<'PY'
import math, sys
south, west, north, east = 22.65, 86.05, 22.92, 86.38
def x(lng): return (lng + 180.0) / 360.0
def y(lat):
    s = math.sin(math.radians(lat))
    return 0.5 - math.log((1 + s) / (1 - s)) / (4 * math.pi)
for z in range(int(sys.argv[1]), int(sys.argv[2]) + 1):
    n = 2 ** z
    for tx in range(int(x(west) * n), math.ceil(x(east) * n)):
        for ty in range(int(y(north) * n), math.ceil(y(south) * n)):
            print(z, tx, ty)
PY
expected=$(wc -l < "$work/tiles.txt")
log "Rendering $expected tiles (z$MIN_ZOOM..z$MAX_ZOOM) with $RENDER_JOBS workers"
export OUT="$work/out"
xargs -P "$RENDER_JOBS" -L 1 sh -c '
    mkdir -p "$OUT/$1/$2"
    curl -fsS --retry 3 -o "$OUT/$1/$2/$3.webp" "http://127.0.0.1:8080/styles/steel-city-oled/$1/$2/$3@2x.webp"
' render < "$work/tiles.txt"
rendered=$(find "$work/out" -name '*.webp' -size +0 | wc -l)
[[ $rendered -eq $expected ]] || { echo "Rendered $rendered of $expected tiles" >&2; exit 1; }
size=$(du -sh "$work/out" | cut -f1)
log "Rendered $rendered tiles ($size)"

python3 - "$TILE_VERSION" "$build" "$MIN_ZOOM" "$MAX_ZOOM" "$rendered" > "$work/manifest.json" <<'PY'
import json, sys, datetime
version, build, zmin, zmax, count = sys.argv[1:]
print(json.dumps({
    "version": version,
    "urlTemplate": "{baseUrl}/" + version + "/{z}/{x}/{y}.webp",
    "bbox": [86.05, 22.65, 86.38, 22.92],
    "minZoom": int(zmin), "maxZoom": int(zmax), "tileSizePx": 512, "tiles": int(count),
    "source": "protomaps-" + build,
    "attribution": "© OpenStreetMap contributors",
    "attributionUrl": "https://www.openstreetmap.org/copyright",
    "builtAt": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
}, indent=2))
PY

if [[ $DRY_RUN == 1 ]]; then
    log "DRY_RUN=1: skipping upload"
    if [[ -n ${WORK_DIR:-} ]]; then log "Tiles are in $work/out"; fi
    exit 0
fi

# ---- 3. Upload --------------------------------------------------------------------------------
s3() { aws --endpoint-url "$R2_ENDPOINT" "$@"; }
list_failed() {
    echo "Could not list $R2_BUCKET/$TILE_VERSION/ via $UPLOADER (exit $1). Refusing to upload:" \
        "an unreadable prefix is never treated as empty." >&2
    exit 1
}

# Overwrite protection fails closed: any listing error stops the run before the first upload.
case $UPLOADER in
    aws)
        command -v aws >/dev/null 2>&1 || { echo "aws CLI not found" >&2; exit 1; }
        rc=0
        existing=$(s3 s3api list-objects-v2 --bucket "$R2_BUCKET" --prefix "$TILE_VERSION/" \
            --page-size 1 --max-items 1 --query 'length(Contents || `[]`)' --output text) || rc=$?
        ((rc == 0)) || list_failed "$rc"
        ;;
    rclone)
        command -v rclone >/dev/null 2>&1 || { echo "rclone not found" >&2; exit 1; }
        # The remote is configured from the environment only; nothing is written to disk. Exported
        # here in the main shell (not inside $(...)) so every later rclone call sees it.
        export RCLONE_CONFIG_R2_TYPE=s3 RCLONE_CONFIG_R2_PROVIDER=Cloudflare
        export RCLONE_CONFIG_R2_ENDPOINT="$R2_ENDPOINT" RCLONE_CONFIG_R2_ACL=private
        export RCLONE_CONFIG_R2_ACCESS_KEY_ID="$AWS_ACCESS_KEY_ID"
        export RCLONE_CONFIG_R2_SECRET_ACCESS_KEY="$AWS_SECRET_ACCESS_KEY"
        remote="r2:$R2_BUCKET"
        rc=0
        listing=$(rclone lsf --max-depth 1 "$remote/$TILE_VERSION/") || rc=$?
        case $rc in
            0) existing=$(grep -c . <<<"$listing" || true) ;;
            # rclone exit 3 is "directory not found": nothing has been published under this prefix.
            3) existing=0 ;;
            *) list_failed "$rc" ;;
        esac
        ;;
    *) echo "UPLOADER must be aws or rclone" >&2; exit 2 ;;
esac
[[ $existing =~ ^[0-9]+$ ]] ||
    { echo "Unexpected listing result '$existing' for $R2_BUCKET/$TILE_VERSION/. Refusing to upload." >&2; exit 1; }
if ((existing > 0)) && [[ $FORCE != 1 ]]; then
    echo "$R2_BUCKET/$TILE_VERSION/ already exists. Tiles are immutable: bump TILE_VERSION (or FORCE=1)." >&2
    exit 1
fi

log "Uploading to $R2_BUCKET/$TILE_VERSION/ via $UPLOADER"
case $UPLOADER in
    aws)
        s3 s3 cp "$work/out" "s3://$R2_BUCKET/$TILE_VERSION/" --recursive --only-show-errors \
            --content-type image/webp --cache-control "$IMMUTABLE"
        s3 s3 cp "$work/manifest.json" "s3://$R2_BUCKET/manifest.json" --only-show-errors \
            --content-type application/json --cache-control "public, max-age=300"
        ;;
    rclone)
        rclone copy "$work/out" "$remote/$TILE_VERSION" --transfers 32 --checkers 32 \
            --header-upload "Cache-Control: $IMMUTABLE" --header-upload "Content-Type: image/webp"
        rclone copyto "$work/manifest.json" "$remote/manifest.json" \
            --header-upload "Cache-Control: public, max-age=300" --header-upload "Content-Type: application/json"
        ;;
esac
log "Published $rendered tiles: $R2_BUCKET/$TILE_VERSION/{z}/{x}/{y}.webp"
