package tech.jamshedpur.map.geo

import androidx.compose.runtime.Immutable
import kotlin.math.PI
import kotlin.math.atan
import kotlin.math.cos
import kotlin.math.floor
import kotlin.math.ln
import kotlin.math.pow
import kotlin.math.sin
import kotlin.math.sinh

/** A point in normalized Web Mercator space: x and y both run 0..1, y grows southwards. */
@Immutable
data class MercatorPoint(val x: Double, val y: Double)

/** A rectangle in normalized Web Mercator space (top < bottom because y grows southwards). */
@Immutable
data class MercatorRect(
    val left: Double,
    val top: Double,
    val right: Double,
    val bottom: Double,
) {
    val width: Double get() = right - left
    val height: Double get() = bottom - top
    val centerX: Double get() = (left + right) / 2.0
    val centerY: Double get() = (top + bottom) / 2.0
    val isEmpty: Boolean get() = right <= left || bottom <= top

    fun contains(x: Double, y: Double): Boolean = x in left..right && y in top..bottom

    /** Overlap of the two rectangles, or null when they do not overlap. */
    fun intersect(other: MercatorRect): MercatorRect? {
        val l = maxOf(left, other.left)
        val t = maxOf(top, other.top)
        val r = minOf(right, other.right)
        val b = minOf(bottom, other.bottom)
        return if (r > l && b > t) MercatorRect(l, t, r, b) else null
    }
}

/**
 * Double-precision spherical Web Mercator (EPSG:3857) in normalized units.
 *
 * Float is not precise enough for the camera: one Float step near x = 0.74 is about 6e-8 of the
 * world, which is roughly 2.8 dp at zoom 17.5, so everything here stays in Double.
 */
object WebMercator {
    const val MAX_LATITUDE = 85.05112877980659

    /** Size of one zoom-0 tile in dp. A raster tile of `512 px` is a 256 dp tile drawn @2x. */
    const val TILE_SIZE_DP = 256.0

    /** Equatorial circumference used by EPSG:3857, in metres. */
    const val EARTH_CIRCUMFERENCE_M = 40_075_016.68557849

    private const val DEG_TO_RAD = PI / 180.0
    private const val RAD_TO_DEG = 180.0 / PI

    fun lngToX(lng: Double): Double = (lng + 180.0) / 360.0

    fun latToY(lat: Double): Double {
        val s = sin(lat.coerceIn(-MAX_LATITUDE, MAX_LATITUDE) * DEG_TO_RAD)
        return 0.5 - ln((1.0 + s) / (1.0 - s)) / (4.0 * PI)
    }

    fun xToLng(x: Double): Double = x * 360.0 - 180.0

    fun yToLat(y: Double): Double = atan(sinh(PI * (1.0 - 2.0 * y))) * RAD_TO_DEG

    fun project(latLng: LatLng): MercatorPoint = MercatorPoint(lngToX(latLng.lng), latToY(latLng.lat))

    fun unproject(point: MercatorPoint): LatLng = unproject(point.x, point.y)

    fun unproject(x: Double, y: Double): LatLng = LatLng(yToLat(y), xToLng(x))

    /** Number of tiles along one axis at [z]. */
    fun tilesPerAxis(z: Int): Int {
        require(z in 0..MAX_TILE_ZOOM) { "z=$z out of range" }
        return 1 shl z
    }

    /** Column of the tile containing [lng] at [z]. */
    fun tileX(lng: Double, z: Int): Int {
        val n = tilesPerAxis(z)
        return floor(lngToX(lng) * n).toInt().coerceIn(0, n - 1)
    }

    /** Row of the tile containing [lat] at [z]. */
    fun tileY(lat: Double, z: Int): Int {
        val n = tilesPerAxis(z)
        return floor(latToY(lat) * n).toInt().coerceIn(0, n - 1)
    }

    /** Width of the whole world in dp at a fractional camera [zoom]. */
    fun worldSizeDp(zoom: Double): Double = TILE_SIZE_DP * 2.0.pow(zoom)

    /** Ground distance covered by one dp at [lat] and [zoom]. */
    fun metersPerDp(lat: Double, zoom: Double): Double =
        EARTH_CIRCUMFERENCE_M * cos(lat * DEG_TO_RAD) / worldSizeDp(zoom)

    const val MAX_TILE_ZOOM = 30
}

/**
 * The Jamshedpur Radar service area. The camera never shows anything outside this box; when the
 * box is smaller than the viewport it is centered and the rest is painted CanvasBlack.
 */
object JamshedpurBounds {
    const val SOUTH = 22.65
    const val NORTH = 22.92
    const val WEST = 86.05
    const val EAST = 86.38

    const val MIN_ZOOM = 10.5f
    const val MAX_ZOOM = 17.5f
    const val DEFAULT_ZOOM = 12.8f

    val Bounds: GeoBounds = GeoBounds(south = SOUTH, west = WEST, north = NORTH, east = EAST)

    /** Sakchi, the historic city center. */
    val DefaultCenter: LatLng = LatLng(22.8046, 86.2029)

    val MercatorBounds: MercatorRect = Bounds.toMercatorRect()
}
