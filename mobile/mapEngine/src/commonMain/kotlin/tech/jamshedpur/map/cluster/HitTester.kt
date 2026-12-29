package tech.jamshedpur.map.cluster

import androidx.compose.ui.geometry.Offset
import kotlin.math.max
import tech.jamshedpur.map.camera.MapCameraState
import tech.jamshedpur.map.camera.MapProjection

/**
 * Finds the pin or cluster under a tap. Each item accepts taps within
 * `max(drawn radius, 24 dp)` of its center, so every target is at least 48 dp across. When
 * targets overlap, the one whose center is nearest the tap wins.
 */
object HitTester {
    fun hitTest(items: List<ClusterItem>, projection: MapProjection, tapPx: Offset): ClusterItem? {
        val density = projection.density
        val minRadiusPx = MarkerMetrics.MIN_TOUCH_RADIUS_DP * density
        var best: ClusterItem? = null
        var bestDistanceSquared = Float.POSITIVE_INFINITY
        for (item in items) {
            val dx = projection.worldToScreenX(item.worldX) - tapPx.x
            val dy = projection.worldToScreenY(item.worldY) - tapPx.y
            val radius = max(MarkerMetrics.radiusDp(item) * density, minRadiusPx)
            val distanceSquared = dx * dx + dy * dy
            if (distanceSquared <= radius * radius && distanceSquared < bestDistanceSquared) {
                best = item
                bestDistanceSquared = distanceSquared
            }
        }
        return best
    }

    fun hitTest(items: List<ClusterItem>, camera: MapCameraState, tapPx: Offset): ClusterItem? =
        hitTest(items, camera.projection(), tapPx)
}
