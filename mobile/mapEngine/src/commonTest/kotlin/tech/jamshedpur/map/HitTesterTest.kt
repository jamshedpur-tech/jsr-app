package tech.jamshedpur.map

import androidx.compose.ui.geometry.Offset
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertNull
import tech.jamshedpur.map.camera.MapCameraState
import tech.jamshedpur.map.cluster.ClusterItem
import tech.jamshedpur.map.cluster.GridClusterer
import tech.jamshedpur.map.cluster.HitTester
import tech.jamshedpur.map.cluster.MapMarker
import tech.jamshedpur.map.cluster.MarkerMetrics
import tech.jamshedpur.map.geo.GeoBounds
import tech.jamshedpur.map.geo.WebMercator

private const val SCREEN_DENSITY = 2.625f

class HitTesterTest {
    private val density = SCREEN_DENSITY
    private val camera = MapCameraState(initialZoom = 15f).apply { updateViewport(1080, 2340, SCREEN_DENSITY) }
    private val center = Offset(540f, 1170f)

    private fun dp(value: Float) = value * density

    private fun markerAt(id: String, screen: Offset, selected: Boolean = false): ClusterItem.Single {
        val latLng = camera.screenToLatLng(screen)
        val marker = MapMarker(id, latLng.lat, latLng.lng, "c", 0xFFFF8A2B.toInt(), 0xFF121722.toInt(), isSelected = selected)
        return ClusterItem.Single(marker, WebMercator.lngToX(marker.lng), WebMercator.latToY(marker.lat))
    }

    private fun clusterAt(count: Int, screen: Offset): ClusterItem.Cluster {
        val world = camera.screenToWorld(screen)
        val latLng = WebMercator.unproject(world)
        return ClusterItem.Cluster(
            key = "cluster:x",
            count = count,
            dominantAccentArgb = 0xFF22D3EE.toInt(),
            lat = latLng.lat,
            lng = latLng.lng,
            memberIds = List(count) { "m$it" },
            bounds = GeoBounds(latLng.lat, latLng.lng, latLng.lat, latLng.lng),
            worldX = world.x,
            worldY = world.y,
        )
    }

    @Test
    fun smallPinsGetA48dpTouchTarget() {
        // The pin is drawn 18 dp wide but must accept taps within 24 dp of its center.
        assertEquals(9f, MarkerMetrics.SINGLE_RADIUS_DP)
        val pin = markerAt("pin", center)
        assertEquals(pin, HitTester.hitTest(listOf(pin), camera, center + Offset(dp(23.5f), 0f)))
        assertEquals(pin, HitTester.hitTest(listOf(pin), camera, center + Offset(dp(16f), dp(16f))))
        assertNull(HitTester.hitTest(listOf(pin), camera, center + Offset(dp(24.5f), 0f)))
        assertNull(HitTester.hitTest(listOf(pin), camera, center + Offset(0f, dp(30f))))
        val selected = markerAt("sel", center, selected = true)
        assertEquals(selected, HitTester.hitTest(listOf(selected), camera, center + Offset(0f, -dp(23.5f))))
    }

    @Test
    fun bigClustersUseTheirDrawnRadius() {
        val cluster = clusterAt(1_000, center)
        assertEquals(26f, MarkerMetrics.clusterRadiusDp(1_000))
        assertEquals(cluster, HitTester.hitTest(listOf(cluster), camera, center + Offset(dp(25.5f), 0f)))
        assertNull(HitTester.hitTest(listOf(cluster), camera, center + Offset(dp(26.5f), 0f)))
        // A 2-pin cluster is drawn ~16 dp but still gets the 24 dp minimum.
        val small = clusterAt(2, center)
        assertEquals(small, HitTester.hitTest(listOf(small), camera, center + Offset(dp(23.5f), 0f)))
    }

    @Test
    fun nearestOverlappingTargetWins() {
        val left = markerAt("left", center + Offset(-dp(16f), 0f))
        val right = markerAt("right", center + Offset(dp(10f), 0f))
        assertEquals(right, HitTester.hitTest(listOf(left, right), camera, center))
        assertEquals(left, HitTester.hitTest(listOf(right, left), camera, center + Offset(-dp(8f), 0f)))
        assertNull(HitTester.hitTest(emptyList(), camera, center))
    }

    @Test
    fun tapOnAClusteredPairReturnsTheCluster() {
        val a = markerAt("a", center).marker
        val b = markerAt("b", center + Offset(dp(4f), dp(3f))).marker
        val items = GridClusterer().cluster(listOf(a, b), camera.zoom)
        val hit = assertIs<ClusterItem.Cluster>(HitTester.hitTest(items, camera, center + Offset(dp(2f), dp(20f))))
        assertEquals(listOf("a", "b"), hit.memberIds)
    }
}
