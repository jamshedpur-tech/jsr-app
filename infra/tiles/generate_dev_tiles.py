#!/usr/bin/env python3
"""Render Steel City OLED dev tiles of Jamshedpur without any map toolchain.

The geometry is the same simplified OpenStreetMap extract the app draws as its offline
backdrop (data/jamshedpur_schematic.json), so dev tiles line up with it exactly.

    python3 infra/tiles/generate_dev_tiles.py                     # PNG, z10..z13, pure Python
    python3 infra/tiles/generate_dev_tiles.py --format webp       # needs Pillow
    python3 infra/tiles/generate_dev_tiles.py --max-zoom 14 --out /tmp/jsr-tiles

Output layout: <out>/<z>/<x>/<y>.<ext>, 512 px tiles (256 dp @2x) matching
RasterTileSource("<base>", "{baseUrl}/{z}/{x}/{y}.png"). Upload to the dev MinIO with:

    mc alias set dev http://127.0.0.1:9000 localdev localdev
    mc mb --ignore-existing dev/jsr-tiles && mc anonymous set download dev/jsr-tiles
    mc cp --recursive <out>/ dev/jsr-tiles/dev/

Pure-Python rendering is anti-aliased but slow (about a second per 512 px tile); Pillow is used
automatically when installed. Production tiles come from build_and_upload.sh instead.
Map data © OpenStreetMap contributors (ODbL 1.0).
"""

from __future__ import annotations

import argparse
import json
import math
import struct
import sys
import tempfile
import time
import zlib
from pathlib import Path

try:  # Optional: faster rendering, WebP output and labels.
    from PIL import Image, ImageDraw, ImageFont  # type: ignore
except ImportError:  # pragma: no cover - exercised when Pillow is absent
    Image = ImageDraw = ImageFont = None

HERE = Path(__file__).resolve().parent
DEFAULT_DATA = HERE / "data" / "jamshedpur_schematic.json"

# Steel City OLED palette, pre-composited over #000000 so tiles stay opaque. Keep in sync with
# mobile/mapEngine/.../render/SteelCityMapColors.kt and style/steel-city-oled.json.
CANVAS_BLACK = (0x00, 0x00, 0x00)
WATER_FILL = (0x0A, 0x2A, 0x33)
WATER_LINE = (0x0E, 0x3B, 0x46)
WATER_EDGE = (0x14, 0x55, 0x66)
TRUNK = (0x8C, 0x4C, 0x18)  # MoltenAmber #FF8A2B at 55 %
PRIMARY = (0x2A, 0x34, 0x48)
SECONDARY = (0x24, 0x2D, 0x3F)  # HairlineBorder
TERTIARY = (0x1B, 0x22, 0x30)  # SurfaceHover
RAIL = (0x34, 0x3B, 0x4A)
LABEL = (0x94, 0xA3, 0xB8)  # TextSecondary

# Line widths in dp at zoom 13; scaled by 2^((z-13)*0.55) within [0.55, 2.6].
WIDTH_DP = {"river": 2.6, "trunk": 2.2, "primary": 1.7, "secondary": 1.2, "tertiary": 0.8, "rail": 1.0}
MIN_ZOOM = {"tertiary": 12.5, "rail": 11.5, "secondary": 11.0}
COLOR = {"river": WATER_LINE, "trunk": TRUNK, "primary": PRIMARY, "secondary": SECONDARY,
         "tertiary": TERTIARY, "rail": RAIL}
# Back to front.
LINE_ORDER = ["tertiary", "rail", "secondary", "primary", "trunk"]
JSR_BOUNDS = (22.65, 86.05, 22.92, 86.38)  # south, west, north, east


def width_scale(z: float) -> float:
    return min(2.6, max(0.55, 2 ** ((z - 13) * 0.55)))


def decode_polyline(encoded: str) -> list[tuple[float, float]]:
    """Google encoded polyline (precision 1e5) -> [(lat, lng)]."""
    points, index, lat, lng = [], 0, 0, 0
    while index < len(encoded):
        deltas = []
        for _ in range(2):
            result = shift = 0
            while True:
                b = ord(encoded[index]) - 63
                index += 1
                result |= (b & 0x1F) << shift
                shift += 5
                if b < 0x20:
                    break
            deltas.append(~(result >> 1) if result & 1 else result >> 1)
        lat += deltas[0]
        lng += deltas[1]
        points.append((lat / 1e5, lng / 1e5))
    return points


def lng_to_x(lng: float) -> float:
    return (lng + 180.0) / 360.0


def lat_to_y(lat: float) -> float:
    s = math.sin(math.radians(lat))
    return 0.5 - math.log((1 + s) / (1 - s)) / (4 * math.pi)


def tile_range(z: int) -> tuple[int, int, int, int]:
    """Inclusive (min_x, min_y, max_x, max_y) covering the Jamshedpur box at z."""
    south, west, north, east = JSR_BOUNDS
    n = 2 ** z
    min_x, max_x = int(lng_to_x(west) * n), math.ceil(lng_to_x(east) * n) - 1
    min_y, max_y = int(lat_to_y(north) * n), math.ceil(lat_to_y(south) * n) - 1
    return min_x, min_y, max_x, max_y


class PureCanvas:
    """RGB canvas with anti-aliased thick lines and even-odd polygon fill. No dependencies."""

    def __init__(self, size: int):
        self.size = size
        self.px = bytearray(size * size * 3)

    def _blend(self, x: int, y: int, color: tuple[int, int, int], a: float) -> None:
        i = (y * self.size + x) * 3
        px = self.px
        for c in range(3):
            px[i + c] = int(px[i + c] + (color[c] - px[i + c]) * a + 0.5)

    def line(self, pts: list[tuple[float, float]], color, width: float, dash=None) -> None:
        segments = list(zip(pts, pts[1:]))
        if dash:
            segments = list(_dash(segments, dash))
        half = width / 2.0
        size = self.size
        for (x0, y0), (x1, y1) in segments:
            min_x = max(0, int(min(x0, x1) - half - 1))
            max_x = min(size - 1, int(max(x0, x1) + half + 1))
            min_y = max(0, int(min(y0, y1) - half - 1))
            max_y = min(size - 1, int(max(y0, y1) + half + 1))
            if min_x > max_x or min_y > max_y:
                continue
            dx, dy = x1 - x0, y1 - y0
            length2 = dx * dx + dy * dy
            for py in range(min_y, max_y + 1):
                cy = py + 0.5
                for px in range(min_x, max_x + 1):
                    cx = px + 0.5
                    if length2 == 0:
                        t = 0.0
                    else:
                        t = ((cx - x0) * dx + (cy - y0) * dy) / length2
                        t = 0.0 if t < 0 else 1.0 if t > 1 else t
                    ex, ey = cx - (x0 + t * dx), cy - (y0 + t * dy)
                    coverage = half + 0.5 - math.sqrt(ex * ex + ey * ey)
                    if coverage > 0:
                        self._blend(px, py, color, 1.0 if coverage > 1 else coverage)

    def polygon(self, rings: list[list[tuple[float, float]]], color) -> None:
        edges = []
        for ring in rings:
            for (x0, y0), (x1, y1) in zip(ring, ring[1:] + ring[:1]):
                if y0 != y1:
                    edges.append((x0, y0, x1, y1))
        if not edges:
            return
        top = max(0, int(min(min(e[1], e[3]) for e in edges)))
        bottom = min(self.size - 1, int(max(max(e[1], e[3]) for e in edges)) + 1)
        for py in range(top, bottom + 1):
            cy = py + 0.5
            xs = sorted(
                x0 + (cy - y0) * (x1 - x0) / (y1 - y0)
                for x0, y0, x1, y1 in edges
                if (y0 <= cy < y1) or (y1 <= cy < y0)
            )
            for a, b in zip(xs[0::2], xs[1::2]):
                for px in range(max(0, int(a + 0.5)), min(self.size, int(b + 0.5))):
                    self._blend(px, py, color, 1.0)

    def label(self, *_args) -> None:  # Text needs a font rasterizer; Pillow only.
        pass

    def save(self, path: Path, fmt: str) -> None:
        if fmt != "png":
            raise SystemExit("WebP output needs Pillow: pip install pillow")
        rows = b"".join(
            b"\x00" + bytes(self.px[y * self.size * 3:(y + 1) * self.size * 3]) for y in range(self.size)
        )

        def chunk(tag: bytes, data: bytes) -> bytes:
            return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data))

        header = struct.pack(">IIBBBBB", self.size, self.size, 8, 2, 0, 0, 0)
        path.write_bytes(b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header)
                         + chunk(b"IDAT", zlib.compress(rows, 9)) + chunk(b"IEND", b""))


class PillowCanvas:
    """Pillow renderer: draws at 2x and downsamples for anti-aliasing."""

    SUPERSAMPLE = 2

    def __init__(self, size: int):
        self.size = size
        self.image = Image.new("RGB", (size * self.SUPERSAMPLE,) * 2, CANVAS_BLACK)
        self.draw = ImageDraw.Draw(self.image)
        self.labels: list[tuple[float, float, str, float]] = []

    def _s(self, pts):
        s = self.SUPERSAMPLE
        return [(x * s, y * s) for x, y in pts]

    def line(self, pts, color, width: float, dash=None) -> None:
        segments = [list(pair) for pair in zip(pts, pts[1:])]
        if dash:
            segments = [list(seg) for seg in _dash(list(zip(pts, pts[1:])), dash)]
            for seg in segments:
                self.draw.line(self._s(seg), fill=color, width=max(1, round(width * self.SUPERSAMPLE)))
            return
        w = max(1, round(width * self.SUPERSAMPLE))
        self.draw.line(self._s(pts), fill=color, width=w, joint="curve")
        r = w / 2.0
        for x, y in self._s([pts[0], pts[-1]]):
            self.draw.ellipse((x - r, y - r, x + r, y + r), fill=color)

    def polygon(self, rings, color) -> None:
        for ring in rings:
            if len(ring) >= 3:
                self.draw.polygon(self._s(ring), fill=color)

    def label(self, x: float, y: float, text: str, size_px: float) -> None:
        self.labels.append((x, y, text, size_px))

    def save(self, path: Path, fmt: str) -> None:
        image = self.image.resize((self.size, self.size), Image.LANCZOS)
        if self.labels:
            draw = ImageDraw.Draw(image)
            for x, y, text, size_px in self.labels:
                try:
                    font = ImageFont.load_default(size=size_px)
                except TypeError:  # Pillow < 10.1 has a fixed-size bitmap font only.
                    font = ImageFont.load_default()
                draw.text((x, y), text, fill=LABEL, font=font, anchor="mt",
                          stroke_width=2, stroke_fill=CANVAS_BLACK)
        if fmt == "webp":
            image.save(path, "WEBP", quality=82, method=6)
        else:
            image.save(path, "PNG", optimize=True)


def _dash(segments, pattern):
    """Split segments into dashes of pattern = (on, off) px."""
    on, off = pattern
    carry, drawing = 0.0, True
    for (x0, y0), (x1, y1) in segments:
        length = math.hypot(x1 - x0, y1 - y0)
        pos = 0.0
        while pos < length:
            span = (on if drawing else off) - carry
            full = length - pos >= span
            end = pos + span if full else length
            if drawing and end > pos:
                t0, t1 = pos / length, end / length
                yield ((x0 + (x1 - x0) * t0, y0 + (y1 - y0) * t0), (x0 + (x1 - x0) * t1, y0 + (y1 - y0) * t1))
            if full:  # Dash or gap finished: toggle. Always progresses, even when span rounds to 0.
                carry, drawing = 0.0, not drawing
            else:  # Segment ended mid-dash: carry the used length into the next segment.
                carry += length - pos
            pos = end


def render_tile(data: dict, z: int, x: int, y: int, size: int, use_pillow: bool):
    canvas = PillowCanvas(size) if use_pillow else PureCanvas(size)
    n = 2 ** z
    px_per_dp = size / 256.0
    scale = width_scale(z) * px_per_dp
    margin = 8 * px_per_dp * width_scale(z)

    def project(points):
        return [((lng_to_x(lng) * n - x) * size, (lat_to_y(lat) * n - y) * size) for lat, lng in points]

    def visible(pts):
        xs = [p[0] for p in pts]
        ys = [p[1] for p in pts]
        return max(xs) >= -margin and min(xs) <= size + margin and max(ys) >= -margin and min(ys) <= size + margin

    by_kind: dict[str, list[list[tuple[float, float]]]] = {}
    for layer in data["layers"]:
        for encoded in layer["polylines"]:
            pts = project(decode_polyline(encoded))
            if len(pts) >= 2 and visible(pts):
                by_kind.setdefault(layer["kind"], []).append(pts)

    lakes = by_kind.get("lake", [])
    for ring in lakes:
        canvas.polygon([ring], WATER_FILL)
    for ring in lakes:
        canvas.line(ring + ring[:1], WATER_EDGE, 1.0 * px_per_dp)
    for pts in by_kind.get("river", []):
        canvas.line(pts, WATER_LINE, WIDTH_DP["river"] * scale)
    for kind in LINE_ORDER:
        if z < MIN_ZOOM.get(kind, 0):
            continue
        dash = (6 * px_per_dp, 4 * px_per_dp) if kind == "rail" else None
        for pts in by_kind.get(kind, []):
            canvas.line(pts, COLOR[kind], WIDTH_DP[kind] * scale, dash)
    if z >= 12:
        for place in data["places"]:
            (px, py), = project([(place["lat"], place["lng"])])
            if 0 <= px < size and 0 <= py < size:
                canvas.label(px, py + 3 * px_per_dp, place["name"], 11 * px_per_dp)
    return canvas


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--out", type=Path, default=Path(tempfile.gettempdir()) / "jsr-dev-tiles",
                        help="output directory (default: <tmp>/jsr-dev-tiles)")
    parser.add_argument("--min-zoom", type=int, default=10)
    parser.add_argument("--max-zoom", type=int, default=13)
    parser.add_argument("--tile-size", type=int, default=512, help="pixels (512 = 256 dp @2x)")
    parser.add_argument("--format", choices=("png", "webp"), default="png")
    parser.add_argument("--data", type=Path, default=DEFAULT_DATA)
    parser.add_argument("--pure", action="store_true", help="ignore Pillow even when installed")
    args = parser.parse_args(argv)

    if not 0 <= args.min_zoom <= args.max_zoom <= 17:
        parser.error("need 0 <= --min-zoom <= --max-zoom <= 17")
    use_pillow = Image is not None and not args.pure
    if args.format == "webp" and not use_pillow:
        parser.error("--format webp needs Pillow (pip install pillow)")

    data = json.loads(args.data.read_text(encoding="utf-8"))
    started, total = time.monotonic(), 0
    for z in range(args.min_zoom, args.max_zoom + 1):
        min_x, min_y, max_x, max_y = tile_range(z)
        count = (max_x - min_x + 1) * (max_y - min_y + 1)
        print(f"z{z}: {count} tiles ({'Pillow' if use_pillow else 'pure Python'})", flush=True)
        for tx in range(min_x, max_x + 1):
            for ty in range(min_y, max_y + 1):
                path = args.out / str(z) / str(tx) / f"{ty}.{args.format}"
                path.parent.mkdir(parents=True, exist_ok=True)
                render_tile(data, z, tx, ty, args.tile_size, use_pillow).save(path, args.format)
                total += 1
    print(f"wrote {total} tiles to {args.out} in {time.monotonic() - started:.1f}s")
    return 0


if __name__ == "__main__":
    sys.exit(main())
