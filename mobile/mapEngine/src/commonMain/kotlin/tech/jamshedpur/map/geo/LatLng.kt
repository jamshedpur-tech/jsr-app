package tech.jamshedpur.map.geo

import androidx.compose.runtime.Immutable

/** A WGS84 coordinate in degrees. */
@Immutable
data class LatLng(val lat: Double, val lng: Double)

/**
 * An axis-aligned WGS84 box. Degenerate boxes (south == north or west == east) are allowed so a
 * cluster of pins sharing one coordinate still has bounds.
 */
@Immutable
data class GeoBounds(
    val south: Double,
    val west: Double,
    val north: Double,
    val east: Double,
) {
    init {
        require(south <= north) { "south ($south) must be <= north ($north)" }
        require(west <= east) { "west ($west) must be <= east ($east)" }
    }

    /** Mercator midpoint of the box, which is where the camera centers it. */
    val center: LatLng
        get() = toMercatorRect().let { WebMercator.unproject(it.centerX, it.centerY) }

    operator fun contains(point: LatLng): Boolean =
        point.lat in south..north && point.lng in west..east

    fun toMercatorRect(): MercatorRect = MercatorRect(
        left = WebMercator.lngToX(west),
        top = WebMercator.latToY(north),
        right = WebMercator.lngToX(east),
        bottom = WebMercator.latToY(south),
    )

    companion object {
        /** Smallest box containing every point. Throws if [points] is empty. */
        fun of(points: Iterable<LatLng>): GeoBounds {
            val iterator = points.iterator()
            require(iterator.hasNext()) { "points must not be empty" }
            val first = iterator.next()
            var south = first.lat
            var north = first.lat
            var west = first.lng
            var east = first.lng
            while (iterator.hasNext()) {
                val p = iterator.next()
                if (p.lat < south) south = p.lat
                if (p.lat > north) north = p.lat
                if (p.lng < west) west = p.lng
                if (p.lng > east) east = p.lng
            }
            return GeoBounds(south, west, north, east)
        }
    }
}

/** The device position drawn as a cyan dot with an optional accuracy ring. */
@Immutable
data class UserLocation(
    val latLng: LatLng,
    /** Horizontal accuracy radius in metres, or null to draw the dot only. */
    val accuracyM: Float? = null,
)
