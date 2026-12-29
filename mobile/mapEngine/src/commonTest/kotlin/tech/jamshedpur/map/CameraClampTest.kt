package tech.jamshedpur.map

import androidx.compose.runtime.MonotonicFrameClock
import androidx.compose.ui.geometry.Offset
import kotlin.math.abs
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withContext
import tech.jamshedpur.map.camera.MapCameraState
import tech.jamshedpur.map.geo.GeoBounds
import tech.jamshedpur.map.geo.JamshedpurBounds
import tech.jamshedpur.map.geo.LatLng

/** 1080 x 2340 px at 2.625x: a 411 x 891 dp portrait phone. */
private const val WIDTH_PX = 1080
private const val HEIGHT_PX = 2340
private const val DENSITY = 2.625f
private const val EPS = 1e-12

/** Hands out 60 Hz frames immediately and counts them, so decay animations run instantly. */
private class FakeFrameClock : MonotonicFrameClock {
    var frames = 0
        private set
    private var nanos = 0L

    override suspend fun <R> withFrameNanos(onFrame: (frameTimeNanos: Long) -> R): R {
        frames++
        nanos += 16_666_667L
        return onFrame(nanos)
    }
}

class CameraClampTest {
    private val area = JamshedpurBounds.MercatorBounds

    private fun camera(zoom: Float, center: LatLng = JamshedpurBounds.DefaultCenter) =
        MapCameraState(initialCenter = center, initialZoom = zoom).apply {
            updateViewport(WIDTH_PX, HEIGHT_PX, DENSITY)
        }

    @Test
    fun startsOnSakchiAtDefaultZoom() {
        val camera = camera(JamshedpurBounds.DEFAULT_ZOOM)
        assertEquals(12.8f, camera.zoom)
        assertEquals(JamshedpurBounds.DefaultCenter.lat, camera.center.lat, 1e-9)
        assertEquals(JamshedpurBounds.DefaultCenter.lng, camera.center.lng, 1e-9)
        assertFalse(camera.isLetterboxedX)
        assertFalse(camera.isLetterboxedY)
    }

    @Test
    fun zoomIsCappedAt17_5AndFlooredAt10_5() {
        val camera = camera(17f)
        camera.snapTo(zoom = 21f)
        assertEquals(17.5f, camera.zoom)
        camera.snapTo(zoom = 17f)
        camera.zoomAround(64f, Offset(WIDTH_PX / 2f, HEIGHT_PX / 2f))
        assertEquals(17.5f, camera.zoom)
        camera.transform(Offset.Zero, 8f, Offset(100f, 100f))
        assertEquals(17.5f, camera.zoom)
        camera.snapTo(zoom = 3f)
        assertEquals(10.5f, camera.zoom)
        assertEquals(17.5f, MapCameraState(initialZoom = 99f).zoom)
        assertEquals(10.5f, MapCameraState(initialZoom = -1f).zoom)
    }

    @Test
    fun viewportNeverLeavesTheServiceArea() {
        val camera = camera(14f)
        val farAway = listOf(LatLng(28.61, 77.21), LatLng(-33.9, 151.2), LatLng(23.0, 86.2), LatLng(22.5, 86.5))
        for (target in farAway) {
            camera.snapTo(target)
            val visible = camera.projection().visibleWorldRect()
            assertTrue(visible.left >= area.left - EPS && visible.right <= area.right + EPS, "x inside for $target")
            assertTrue(visible.top >= area.top - EPS && visible.bottom <= area.bottom + EPS, "y inside for $target")
        }
        // Delhi is north-west: the viewport sits in the north-west corner.
        camera.snapTo(LatLng(28.61, 77.21))
        val corner = camera.projection().visibleWorldRect()
        assertEquals(area.left, corner.left, EPS)
        assertEquals(area.top, corner.top, EPS)
    }

    @Test
    fun panIsClampedAtTheEdges() {
        val camera = camera(15f)
        repeat(50) { camera.panBy(10_000f, 10_000f) }
        val visible = camera.projection().visibleWorldRect()
        assertEquals(area.left, visible.left, EPS)
        assertEquals(area.top, visible.top, EPS)
        assertFalse(camera.panBy(500f, 500f), "pan past the corner must not move")
        assertTrue(camera.panBy(-500f, -500f), "pan back inside moves")
    }

    @Test
    fun z11LetterboxesVerticallyAndClampsHorizontally() {
        // At z11 the box is ~481 x 426 dp: wider than 411 dp, shorter than 891 dp.
        val camera = camera(11f)
        assertFalse(camera.isLetterboxedX)
        assertTrue(camera.isLetterboxedY)
        for (target in listOf(LatLng(22.92, 86.05), LatLng(22.65, 86.38), JamshedpurBounds.DefaultCenter)) {
            camera.snapTo(target, 11f)
            assertEquals(area.centerY, camera.centerY, EPS, "vertically centered for $target")
            val visible = camera.projection().visibleWorldRect()
            assertTrue(visible.left >= area.left - EPS && visible.right <= area.right + EPS)
            // The black letterbox above and below is the same height.
            assertEquals(area.top - visible.top, visible.bottom - area.bottom, EPS)
        }
        camera.snapTo(LatLng(22.8, 80.0), 11f)
        assertEquals(area.left, camera.projection().visibleWorldRect().left, EPS)
    }

    @Test
    fun z10_5CentersTheWholeCityOnBothAxes() {
        val camera = camera(10.5f, center = LatLng(22.66, 86.37))
        assertTrue(camera.isLetterboxedX)
        assertTrue(camera.isLetterboxedY)
        assertEquals(area.centerX, camera.centerX, EPS)
        assertEquals(area.centerY, camera.centerY, EPS)
        camera.panBy(300f, -200f)
        assertEquals(area.centerX, camera.centerX, EPS)
        assertEquals(area.centerY, camera.centerY, EPS)
        // The whole box is on screen.
        val box = camera.projection().worldToScreen(area)
        assertTrue(box.left > 0f && box.right < WIDTH_PX && box.top > 0f && box.bottom < HEIGHT_PX)
    }

    @Test
    fun pinchKeepsTheWorldPointUnderTheFingers() {
        val camera = camera(14f)
        val focus = Offset(300f, 1500f)
        val before = camera.screenToWorld(focus)
        camera.zoomAround(1.7f, focus)
        val after = camera.screenToWorld(focus)
        assertEquals(before.x, after.x, 1e-11)
        assertEquals(before.y, after.y, 1e-11)

        // transform(): the point under the previous centroid follows the fingers.
        val previousCentroid = Offset(500f, 1000f)
        val pan = Offset(40f, -25f)
        val anchor = camera.screenToWorld(previousCentroid)
        camera.transform(pan, 1.2f, previousCentroid + pan)
        val moved = camera.screenToWorld(previousCentroid + pan)
        assertEquals(anchor.x, moved.x, 1e-11)
        assertEquals(anchor.y, moved.y, 1e-11)
    }

    @Test
    fun screenAndLatLngRoundTrip() {
        val camera = camera(16.25f)
        for (offset in listOf(Offset(0f, 0f), Offset(540f, 1170f), Offset(1079f, 2339f), Offset(12.5f, 1900.25f))) {
            val back = camera.latLngToScreen(camera.screenToLatLng(offset))
            assertTrue(abs(back.x - offset.x) < 0.01f && abs(back.y - offset.y) < 0.01f, "$offset -> $back")
        }
    }

    @Test
    fun fitZoomFramesBoundsWithoutPassingMaxZoom() {
        val camera = camera(12f)
        val fit = camera.fitZoom(JamshedpurBounds.Bounds.toMercatorRect(), paddingPx = 0f)!!
        // Width limits: log2(1080 px / (box width 0.000917 * 256 * 2.625 px)) = log2(1753) ~ 10.78.
        assertTrue(fit in 10.7f..10.85f, "fit=$fit")
        val tiny = GeoBounds(22.80, 86.20, 22.8001, 86.2001)
        assertEquals(17.5f, camera.fitZoom(tiny.toMercatorRect(), 0f))
    }

    @Test
    fun flingMovesTheCameraAndClampsAtTheBounds() = runTest {
        val camera = camera(15f)
        val clock = FakeFrameClock()
        val startX = camera.centerX
        val startY = camera.centerY

        // Finger flicks left: the content follows it, so the camera center moves east.
        withContext(clock) { camera.fling(-6_000f, 0f) }
        assertTrue(camera.centerX > startX, "fling must move the camera (frame 0 has zero travel)")
        assertEquals(startY, camera.centerY, EPS)
        assertTrue(clock.frames > 10, "decay ran for ${clock.frames} frames")

        // Hard flicks toward the bottom-right drag the content there until the viewport is
        // pinned in the north-west corner of the service area.
        repeat(10) { withContext(clock) { camera.fling(20_000f, 20_000f) } }
        val visible = camera.projection().visibleWorldRect()
        assertEquals(area.left, visible.left, EPS)
        assertEquals(area.top, visible.top, EPS)

        // At the corner a fling stops on its first moving frame instead of decaying in place.
        val before = clock.frames
        withContext(clock) { camera.fling(20_000f, 20_000f) }
        assertTrue(clock.frames - before <= 3, "clamped fling ran ${clock.frames - before} frames")
        assertEquals(area.left, camera.projection().visibleWorldRect().left, EPS)
        assertEquals(area.top, camera.projection().visibleWorldRect().top, EPS)
    }
}
