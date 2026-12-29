package tech.jamshedpur.map.cluster

import androidx.compose.runtime.Immutable
import kotlin.math.log10
import tech.jamshedpur.map.geo.LatLng

/** Glyph used for a single pin. Categories get distinct shapes so color is never the only cue. */
enum class MarkerShape { DIAMOND, TRIANGLE, SQUARE, CIRCLE }

/**
 * A pin on the map.
 *
 * @property accentArgb outline / halo color, also used to pick a cluster's color.
 * @property fillArgb body color of the glyph.
 * @property label shown next to the pin while it is selected.
 * @property isSelected selected pins are drawn larger, on top, and are never merged into a cluster.
 */
@Immutable
data class MapMarker(
    val id: String,
    val lat: Double,
    val lng: Double,
    val category: String,
    val accentArgb: Int,
    val fillArgb: Int,
    val shape: MarkerShape = MarkerShape.CIRCLE,
    val label: String? = null,
    val isSelected: Boolean = false,
) {
    val latLng: LatLng get() = LatLng(lat, lng)
}

/** Visual sizes shared by the renderer and the hit tester so taps match what is drawn. */
object MarkerMetrics {
    /** Half-size of a single pin glyph. */
    const val SINGLE_RADIUS_DP = 9f

    /** Half-size of a selected pin glyph. */
    const val SELECTED_RADIUS_DP = 12f

    const val CLUSTER_MIN_RADIUS_DP = 15f
    const val CLUSTER_MAX_RADIUS_DP = 26f

    /** Half of the 48 dp minimum touch target from AGENTS.md. */
    const val MIN_TOUCH_RADIUS_DP = 24f

    /** Grows with log10(count): 2 -> ~16 dp, 100 -> 23 dp, 1000+ -> 26 dp. */
    fun clusterRadiusDp(count: Int): Float =
        (CLUSTER_MIN_RADIUS_DP + 4f * log10(count.coerceAtLeast(1).toFloat()))
            .coerceAtMost(CLUSTER_MAX_RADIUS_DP)

    fun radiusDp(item: ClusterItem): Float = when (item) {
        is ClusterItem.Single -> if (item.marker.isSelected) SELECTED_RADIUS_DP else SINGLE_RADIUS_DP
        is ClusterItem.Cluster -> clusterRadiusDp(item.count)
    }

    /** Short count label: 7, 42, 999, 1.2k, 12k. */
    fun formatCount(count: Int): String = when {
        count < 1_000 -> count.toString()
        count < 10_000 -> {
            val tenths = (count + 50) / 100
            if (tenths % 10 == 0) "${tenths / 10}k" else "${tenths / 10}.${tenths % 10}k"
        }
        else -> "${(count + 500) / 1_000}k"
    }
}
