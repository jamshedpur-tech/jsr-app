# Map tiles

Raster tiles for the Jamshedpur Radar map (`mobile/mapEngine`). The app draws an offline
schematic of the city first and puts these tiles on top when they arrive.

| File | Purpose |
|---|---|
| `style/steel-city-oled.json` | MapLibre / tileserver-gl style for the Protomaps v4 schema, true-black `#000000` |
| `build_and_upload.sh` | Production: Protomaps extract, tileserver-gl render, R2 upload |
| `generate_dev_tiles.py` | Dev/staging: renders z10..z13 from `data/` with no map toolchain |
| `data/jamshedpur_schematic.json` | Simplified OSM rivers, lakes, roads, rail and locality anchors. The app's `JamshedpurSchematic.kt` is generated from this file |
| `gen_schematic_kotlin.py` | Regenerates `JamshedpurSchematic.kt` from the JSON |

## Layout and caching

Tiles are 512 px WebP (256 dp @2x) at `<bucket>/<version>/{z}/{x}/{y}.webp` for the box
22.65..22.92 N, 86.05..86.38 E. Each tile is uploaded with
`Cache-Control: public, max-age=31536000, immutable`, so a published version never changes.
To ship new tiles, publish `v<N+1>` and point the app's `RasterTileSource(baseUrl = ".../v<N+1>")`
at it. `manifest.json` at the bucket root (5-minute TTL) describes the latest version.

| Zoom | Tiles | Cumulative |
|---|---|---|
| 10 | 4 | 4 |
| 11 | 9 | 13 |
| 12 | 20 | 33 |
| 13 | 64 | 97 |
| 14 | 240 | 337 |
| 15 | 868 | 1,205 |
| 16 | 3,294 | 4,499 |
| 17 | 12,947 | 17,446 |

`WebMercatorTest` pins these counts.

## Production (R2)

Run the `tiles` workflow (Actions → tiles → Run workflow) with a new `version`. It needs the
`R2_ENDPOINT`, `R2_TILES_ACCESS_KEY_ID` and `R2_TILES_SECRET_ACCESS_KEY` secrets in the `tiles`
environment, with the R2 token scoped to the tiles bucket. Serve the bucket through a custom
domain such as `tiles.jamshedpur.tech` with a Cloudflare cache rule. Do not use `r2.dev`, which
is rate-limited.

Locally, with Docker and the AWS CLI:

```bash
TILE_VERSION=v1 DRY_RUN=1 WORK_DIR=/tmp/jsr-tiles infra/tiles/build_and_upload.sh
```

## Dev (MinIO)

```bash
python3 infra/tiles/generate_dev_tiles.py --out /tmp/dev-tiles          # PNG, pure Python
mc alias set dev http://127.0.0.1:9000 localdev localdev
mc mb --ignore-existing dev/jsr-tiles && mc anonymous set download dev/jsr-tiles
mc cp --recursive /tmp/dev-tiles/ dev/jsr-tiles/dev/
```

Then use `RasterTileSource(baseUrl = "http://10.0.2.2:9000/jsr-tiles/dev",
urlTemplate = "{baseUrl}/{z}/{x}/{y}.png", maxZoom = 13)` on the Android emulator.

## Updating the offline schematic

`data/jamshedpur_schematic.json` holds Google encoded polylines (precision 1e5, lat/lng order)
simplified from an Overpass extract (Douglas-Peucker, about 30 to 40 m). After editing it,
run `python3 infra/tiles/gen_schematic_kotlin.py`
so the app backdrop and the dev tiles stay identical. Locality anchors are approximate.

Map data © OpenStreetMap contributors, ODbL 1.0. The app shows this credit on every map and
links it to https://www.openstreetmap.org/copyright.
