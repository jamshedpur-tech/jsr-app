package tech.jamshedpur.map.cluster

import androidx.compose.runtime.Immutable
import kotlin.math.floor
import tech.jamshedpur.map.geo.GeoBounds
import tech.jamshedpur.map.geo.JamshedpurBounds
import tech.jamshedpur.map.geo.WebMercator

/** One thing to draw at a zoom level: a lone pin or a group of pins. */
sealed interface ClusterItem {
    /** Stable identity: the marker id, or `cluster:<first member id>`. */
    val key: String
    val lat: Double
    val lng: Double

    /** Position in normalized Mercator units. */
    val worldX: Double
    val worldY: Double
    val count: Int

    @Immutable
    data class Single(
        val marker: MapMarker,
        override val worldX: Double,
        override val worldY: Double,
    ) : ClusterItem {
        override val key: String get() = marker.id
        override val lat: Double get() = marker.lat
        override val lng: Double get() = marker.lng
        override val count: Int get() = 1
    }

    @Immutable
    data class Cluster(
        override val key: String,
        override val count: Int,
        /** Most common accent among members; ties resolve deterministically in member id order. */
        val dominantAccentArgb: Int,
        /** Mercator centroid of the members. */
        override val lat: Double,
        override val lng: Double,
        val memberIds: List<String>,
        val bounds: GeoBounds,
        override val worldX: Double,
        override val worldY: Double,
    ) : ClusterItem
}

/**
 * Greedy radius clustering over a world-anchored spatial hash grid (Supercluster's algorithm
 * with a grid index instead of a KD-tree).
 *
 * At zoom z the cell size and merge radius are [cellSizeDp] converted to world units. Markers are
 * visited in id order; each unvisited marker absorbs every unvisited marker within the radius,
 * found by scanning its 3x3 neighbouring cells. The result depends only on the marker set and the
 * zoom, never on the viewport, so panning does not reshuffle clusters. Selected markers are never
 * merged. 500 pins cluster in well under 1 ms on a phone.
 */
class GridClusterer(
    val cellSizeDp: Float = DEFAULT_CELL_SIZE_DP,
) {
    init {
        require(cellSizeDp > 0f) { "cellSizeDp must be positive" }
    }

    /** Clusters [markers] for camera [zoom]. Prefer [index] when drawing every frame. */
    fun cluster(markers: List<MapMarker>, zoom: Float): List<ClusterItem> =
        ProjectedMarkers(markers).let { clusterProjected(it, zoom) }

    /** Builds a per-zoom-level cache for [markers]. */
    fun index(
        markers: List<MapMarker>,
        minZoom: Float = JamshedpurBounds.MIN_ZOOM,
        maxZoom: Float = JamshedpurBounds.MAX_ZOOM,
        zoomStep: Float = DEFAULT_ZOOM_STEP,
    ): ClusterIndex = ClusterIndex(markers, this, minZoom, maxZoom, zoomStep)

    internal fun clusterProjected(projected: ProjectedMarkers, zoom: Float): List<ClusterItem> {
        val markers = projected.markers
        val n = markers.size
        if (n == 0) return emptyList()
        val wx = projected.worldX
        val wy = projected.worldY
        val cell = cellSizeDp / WebMercator.worldSizeDp(zoom.toDouble())
        val radiusSquared = cell * cell

        val grid = HashMap<Long, MutableList<Int>>(n * 2)
        for (i in 0 until n) {
            if (markers[i].isSelected) continue
            grid.getOrPut(cellKey(cellOf(wx[i], cell), cellOf(wy[i], cell))) { ArrayList(4) }.add(i)
        }

        val consumed = BooleanArray(n)
        val out = ArrayList<ClusterItem>(n)
        for (i in projected.idOrder) {
            if (consumed[i]) continue
            consumed[i] = true
            val seed = markers[i]
            if (seed.isSelected) {
                out.add(ClusterItem.Single(seed, wx[i], wy[i]))
                continue
            }
            val gx = cellOf(wx[i], cell)
            val gy = cellOf(wy[i], cell)
            var members: ArrayList<Int>? = null
            for (dy in -1L..1L) {
                for (dx in -1L..1L) {
                    val bucket = grid[cellKey(gx + dx, gy + dy)] ?: continue
                    for (j in bucket) {
                        if (consumed[j]) continue
                        val ddx = wx[j] - wx[i]
                        val ddy = wy[j] - wy[i]
                        if (ddx * ddx + ddy * ddy <= radiusSquared) {
                            consumed[j] = true
                            if (members == null) {
                                members = ArrayList(8)
                                members.add(i)
                            }
                            members.add(j)
                        }
                    }
                }
            }
            out.add(
                if (members == null) {
                    ClusterItem.Single(seed, wx[i], wy[i])
                } else {
                    buildCluster(projected, members)
                },
            )
        }
        return out
    }

    private fun buildCluster(projected: ProjectedMarkers, members: List<Int>): ClusterItem.Cluster {
        val markers = projected.markers
        // Members are visited in id order so ties and the key are deterministic.
        val sorted = members.sortedBy { projected.rankOf[it] }
        var sumX = 0.0
        var sumY = 0.0
        var south = Double.POSITIVE_INFINITY
        var north = Double.NEGATIVE_INFINITY
        var west = Double.POSITIVE_INFINITY
        var east = Double.NEGATIVE_INFINITY
        val accentCounts = HashMap<Int, Int>()
        var dominant = markers[sorted[0]].accentArgb
        var dominantCount = 0
        val ids = ArrayList<String>(sorted.size)
        for (index in sorted) {
            val m = markers[index]
            ids.add(m.id)
            sumX += projected.worldX[index]
            sumY += projected.worldY[index]
            if (m.lat < south) south = m.lat
            if (m.lat > north) north = m.lat
            if (m.lng < west) west = m.lng
            if (m.lng > east) east = m.lng
            val c = (accentCounts[m.accentArgb] ?: 0) + 1
            accentCounts[m.accentArgb] = c
            if (c > dominantCount) {
                dominantCount = c
                dominant = m.accentArgb
            }
        }
        val cx = sumX / sorted.size
        val cy = sumY / sorted.size
        return ClusterItem.Cluster(
            key = "cluster:${ids[0]}",
            count = sorted.size,
            dominantAccentArgb = dominant,
            lat = WebMercator.yToLat(cy),
            lng = WebMercator.xToLng(cx),
            memberIds = ids,
            bounds = GeoBounds(south = south, west = west, north = north, east = east),
            worldX = cx,
            worldY = cy,
        )
    }

    companion object {
        /** Merge radius and grid cell, in dp. */
        const val DEFAULT_CELL_SIZE_DP = 48f

        /** Zoom quantization of [ClusterIndex]. */
        const val DEFAULT_ZOOM_STEP = 0.5f

        private fun cellOf(world: Double, cell: Double): Long = floor(world / cell).toLong()

        private fun cellKey(gx: Long, gy: Long): Long = (gx shl 32) or (gy and 0xFFFF_FFFFL)
    }
}

/** Markers with their Mercator positions and id ordering computed once. */
internal class ProjectedMarkers(val markers: List<MapMarker>) {
    val worldX = DoubleArray(markers.size) { WebMercator.lngToX(markers[it].lng) }
    val worldY = DoubleArray(markers.size) { WebMercator.latToY(markers[it].lat) }

    /** Marker indices sorted by id (index as tie-breaker for duplicate ids). */
    val idOrder: IntArray = markers.indices
        .sortedWith(compareBy<Int> { markers[it].id }.thenBy { it })
        .toIntArray()

    /** Position of each marker index inside [idOrder]. */
    val rankOf: IntArray = IntArray(markers.size).also { rank ->
        idOrder.forEachIndexed { position, index -> rank[index] = position }
    }
}

/**
 * Clusters for every quantized zoom level of one marker list, computed lazily on first use.
 * Not thread-safe: use it from the UI thread (the map reads it during draw).
 */
class ClusterIndex internal constructor(
    val markers: List<MapMarker>,
    private val clusterer: GridClusterer,
    private val minZoom: Float,
    private val maxZoom: Float,
    private val zoomStep: Float,
) {
    init {
        require(zoomStep > 0f) { "zoomStep must be positive" }
        require(minZoom <= maxZoom) { "minZoom must be <= maxZoom" }
    }

    private val projected = ProjectedMarkers(markers)
    private val levels = HashMap<Int, List<ClusterItem>>()

    /** The quantized level used for [zoom]: floor to [zoomStep] within the zoom limits. */
    fun levelFor(zoom: Float): Float = levelIndex(zoom) * zoomStep

    /** Clusters for camera [zoom], from cache when that level was computed before. */
    fun itemsAt(zoom: Float): List<ClusterItem> {
        val level = levelIndex(zoom)
        return levels.getOrPut(level) { clusterer.clusterProjected(projected, level * zoomStep) }
    }

    /** Computes every level between the zoom limits up front. */
    fun precomputeAll() {
        var level = levelIndex(minZoom)
        val last = levelIndex(maxZoom)
        while (level <= last) {
            itemsAt(level * zoomStep)
            level++
        }
    }

    private fun levelIndex(zoom: Float): Int {
        val z = if (zoom.isNaN()) minZoom else zoom.coerceIn(minZoom, maxZoom)
        // Small epsilon so 12.5f maps to level 25 despite Float rounding.
        return floor(z / zoomStep + 1e-4f).toInt()
    }
}
