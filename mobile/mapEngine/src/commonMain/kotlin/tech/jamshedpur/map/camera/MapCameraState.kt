package tech.jamshedpur.map.camera

import androidx.compose.animation.core.AnimationState
import androidx.compose.animation.core.DecayAnimationSpec
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.animate
import androidx.compose.animation.core.animateDecay
import androidx.compose.animation.core.exponentialDecay
import androidx.compose.animation.core.tween
import androidx.compose.foundation.MutatePriority
import androidx.compose.foundation.MutatorMutex
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableDoubleStateOf
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.saveable.Saver
import androidx.compose.runtime.saveable.listSaver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import kotlin.math.hypot
import kotlin.math.log2
import kotlin.math.min
import kotlin.math.pow
import tech.jamshedpur.map.geo.GeoBounds
import tech.jamshedpur.map.geo.JamshedpurBounds
import tech.jamshedpur.map.geo.LatLng
import tech.jamshedpur.map.geo.MercatorPoint
import tech.jamshedpur.map.geo.MercatorRect
import tech.jamshedpur.map.geo.WebMercator

/**
 * Camera for [tech.jamshedpur.map.render.JsrMap].
 *
 * The center is stored as Double normalized Mercator ([centerX], [centerY]) and the zoom as a
 * Float clamped to [minZoom]..[maxZoom]. Every mutation is clamped so the viewport never leaves
 * [bounds]: on an axis where the box is narrower than the viewport the box is centered instead
 * (the renderer paints the rest `#000000`, which is invisible on OLED).
 *
 * All values are snapshot state. Read them in the draw phase (Canvas / drawWithCache) so that
 * panning and zooming only redraw and never recompose.
 */
@Stable
class MapCameraState(
    initialCenter: LatLng = JamshedpurBounds.DefaultCenter,
    initialZoom: Float = JamshedpurBounds.DEFAULT_ZOOM,
    val bounds: GeoBounds = JamshedpurBounds.Bounds,
    val minZoom: Float = JamshedpurBounds.MIN_ZOOM,
    val maxZoom: Float = JamshedpurBounds.MAX_ZOOM,
) {
    init {
        require(minZoom <= maxZoom) { "minZoom ($minZoom) must be <= maxZoom ($maxZoom)" }
    }

    /** [bounds] in normalized Mercator units. */
    val mercatorBounds: MercatorRect = bounds.toMercatorRect()

    var centerX: Double by mutableDoubleStateOf(WebMercator.lngToX(initialCenter.lng))
        private set
    var centerY: Double by mutableDoubleStateOf(WebMercator.latToY(initialCenter.lat))
        private set
    var zoom: Float by mutableFloatStateOf(initialZoom.coerceIn(minZoom, maxZoom))
        private set

    var viewportWidthPx: Int by mutableIntStateOf(0)
        private set
    var viewportHeightPx: Int by mutableIntStateOf(0)
        private set

    /** Pixels per dp of the hosting screen. Set by the map through [updateViewport]. */
    var density: Float by mutableFloatStateOf(1f)
        private set

    private val mutatorMutex = MutatorMutex()

    init {
        applyCamera(centerX, centerY, zoom)
    }

    val center: LatLng get() = WebMercator.unproject(centerX, centerY)

    /** Width of the whole world in px at the current zoom. */
    val worldSizePx: Double get() = worldSizePxAt(zoom)

    /** True when the whole service area fits horizontally and is letterboxed left and right. */
    val isLetterboxedX: Boolean
        get() = viewportWidthPx / worldSizePx >= mercatorBounds.width

    /** True when the whole service area fits vertically and is letterboxed top and bottom. */
    val isLetterboxedY: Boolean
        get() = viewportHeightPx / worldSizePx >= mercatorBounds.height

    /**
     * Immutable snapshot of the camera for one frame. Reading it subscribes the caller to every
     * camera field, so call it inside the draw phase.
     */
    fun projection(): MapProjection = MapProjection(
        centerX = centerX,
        centerY = centerY,
        zoom = zoom,
        worldSizePx = worldSizePx,
        viewportWidthPx = viewportWidthPx,
        viewportHeightPx = viewportHeightPx,
        density = density,
    )

    // ---- Conversions --------------------------------------------------------------------------

    fun worldToScreen(x: Double, y: Double): Offset = projection().worldToScreen(x, y)

    fun screenToWorld(offset: Offset): MercatorPoint = projection().screenToWorld(offset)

    fun latLngToScreen(latLng: LatLng): Offset = projection().latLngToScreen(latLng)

    fun screenToLatLng(offset: Offset): LatLng = projection().screenToLatLng(offset)

    // ---- Immediate mutations (used by gestures) -----------------------------------------------

    /** Called by the map on layout. Re-clamps the camera for the new viewport. */
    fun updateViewport(widthPx: Int, heightPx: Int, density: Float) {
        require(widthPx >= 0 && heightPx >= 0) { "viewport must not be negative" }
        require(density > 0f) { "density must be positive" }
        viewportWidthPx = widthPx
        viewportHeightPx = heightPx
        this.density = density
        applyCamera(centerX, centerY, zoom)
    }

    /** Jumps to [center] / [zoom] without animation (both clamped). */
    fun snapTo(center: LatLng = this.center, zoom: Float = this.zoom) {
        applyCamera(WebMercator.lngToX(center.lng), WebMercator.latToY(center.lat), zoom)
    }

    /**
     * Moves the map content by ([dxPx], [dyPx]) screen pixels, as a finger drag does.
     * Returns false when clamping prevented any movement.
     */
    fun panBy(dxPx: Float, dyPx: Float): Boolean {
        val ws = worldSizePx
        val beforeX = centerX
        val beforeY = centerY
        applyCamera(centerX - dxPx / ws, centerY - dyPx / ws, zoom)
        return beforeX != centerX || beforeY != centerY
    }

    /** Multiplies the scale by [scale] keeping the world point under [focusPx] fixed. */
    fun zoomAround(scale: Float, focusPx: Offset) {
        if (!(scale > 0f) || scale.isInfinite()) return
        val focusWorld = screenToWorld(focusPx)
        setZoomKeepingFocus(zoom + log2(scale), focusPx, focusWorld)
    }

    /**
     * One pinch frame: the world point that was under the previous centroid (`centroid - pan`)
     * ends up under [centroidPx] at the new scale.
     */
    fun transform(panPx: Offset, scale: Float, centroidPx: Offset) {
        if (!(scale > 0f) || scale.isInfinite()) return
        val anchorWorld = screenToWorld(centroidPx - panPx)
        setZoomKeepingFocus(zoom + log2(scale), centroidPx, anchorWorld)
    }

    // ---- Animations -----------------------------------------------------------------------------

    /** Cancels a running [animateTo], [zoomBy], [animateToBounds] or [fling]. */
    suspend fun stopAnimation() {
        mutatorMutex.mutate(MutatePriority.UserInput) {}
    }

    /** Animates center and zoom together with an ease-in-out curve. */
    suspend fun animateTo(
        target: LatLng = center,
        zoom: Float = this.zoom,
        durationMillis: Int = DEFAULT_ANIMATION_MILLIS,
    ) {
        val targetX = WebMercator.lngToX(target.lng)
        val targetY = WebMercator.latToY(target.lat)
        val targetZoom = clampZoom(zoom)
        mutatorMutex.mutate(MutatePriority.Default) {
            val startX = centerX
            val startY = centerY
            val startZoom = this.zoom
            animate(
                initialValue = 0f,
                targetValue = 1f,
                animationSpec = tween(durationMillis, easing = FastOutSlowInEasing),
            ) { t, _ ->
                applyCamera(
                    startX + (targetX - startX) * t,
                    startY + (targetY - startY) * t,
                    startZoom + (targetZoom - startZoom) * t,
                )
            }
        }
    }

    /**
     * Animates the zoom by [delta] levels around [focusPx] (viewport center when null), as
     * double-tap (+1) and two-finger tap (-1) do.
     */
    suspend fun zoomBy(
        delta: Float,
        focusPx: Offset? = null,
        durationMillis: Int = ZOOM_ANIMATION_MILLIS,
    ) {
        mutatorMutex.mutate(MutatePriority.Default) {
            val startZoom = zoom
            val targetZoom = clampZoom(startZoom + delta)
            if (targetZoom == startZoom) return@mutate
            val focus = focusPx ?: Offset(viewportWidthPx / 2f, viewportHeightPx / 2f)
            val focusWorld = screenToWorld(focus)
            animate(
                initialValue = startZoom,
                targetValue = targetZoom,
                animationSpec = tween(durationMillis, easing = FastOutSlowInEasing),
            ) { z, _ -> setZoomKeepingFocus(z, focus, focusWorld) }
        }
    }

    /**
     * Animates so that [target] fits inside the viewport minus [paddingPx] on every side, never
     * zooming past [maxZoom]. A zero-area box (pins on one coordinate) zooms in by [pointZoomIn].
     */
    suspend fun animateToBounds(
        target: GeoBounds,
        paddingPx: Float = 0f,
        maxZoom: Float = this.maxZoom,
        pointZoomIn: Float = 2f,
        durationMillis: Int = DEFAULT_ANIMATION_MILLIS,
    ) {
        val rect = target.toMercatorRect()
        val zoom = fitZoom(rect, paddingPx)?.coerceAtMost(maxZoom) ?: (this.zoom + pointZoomIn)
        animateTo(
            target = WebMercator.unproject(rect.centerX, rect.centerY),
            zoom = zoom.coerceAtMost(maxZoom),
            durationMillis = durationMillis,
        )
    }

    /**
     * Decelerating pan started by a finger fling with velocity ([velocityXPxPerSec],
     * [velocityYPxPerSec]). Clamped every frame; stops early when it hits the bounds on both axes.
     */
    suspend fun fling(velocityXPxPerSec: Float, velocityYPxPerSec: Float) {
        val speed = hypot(velocityXPxPerSec, velocityYPxPerSec)
        if (!(speed >= 1f) || speed.isInfinite()) return
        val unitX = velocityXPxPerSec / speed
        val unitY = velocityYPxPerSec / speed
        val decay: DecayAnimationSpec<Float> = exponentialDecay(frictionMultiplier = FLING_FRICTION)
        mutatorMutex.mutate(MutatePriority.UserInput) {
            var travelled = 0f
            AnimationState(initialValue = 0f, initialVelocity = speed).animateDecay(decay) {
                val step = value - travelled
                travelled = value
                val dx = unitX * step
                val dy = unitY * step
                // The first frame reports the initial value (zero travel). panBy(0, 0) returns
                // false, which would otherwise read as "hit the bounds" and cancel every fling.
                if (dx == 0f && dy == 0f) return@animateDecay
                if (!panBy(dx, dy)) cancelAnimation()
            }
        }
    }

    // ---- Clamping ---------------------------------------------------------------------------------

    /** Zoom at which [rect] fits the padded viewport, or null for a zero-area rect / no viewport. */
    internal fun fitZoom(rect: MercatorRect, paddingPx: Float): Float? {
        val availableW = viewportWidthPx - 2 * paddingPx
        val availableH = viewportHeightPx - 2 * paddingPx
        if (availableW <= 0f || availableH <= 0f) return null
        if (rect.width <= 0.0 && rect.height <= 0.0) return null
        val tilePx = WebMercator.TILE_SIZE_DP * density
        val zoomX = if (rect.width > 0.0) log2(availableW / (rect.width * tilePx)) else Double.MAX_VALUE
        val zoomY = if (rect.height > 0.0) log2(availableH / (rect.height * tilePx)) else Double.MAX_VALUE
        return clampZoom(min(zoomX, zoomY).toFloat())
    }

    private fun worldSizePxAt(zoom: Float): Double =
        WebMercator.TILE_SIZE_DP * density * 2.0.pow(zoom.toDouble())

    private fun clampZoom(zoom: Float): Float =
        if (zoom.isNaN()) this.zoom else zoom.coerceIn(minZoom, maxZoom)

    private fun setZoomKeepingFocus(newZoom: Float, focusPx: Offset, focusWorld: MercatorPoint) {
        val z = clampZoom(newZoom)
        val ws = worldSizePxAt(z)
        applyCamera(
            focusWorld.x - (focusPx.x - viewportWidthPx / 2.0) / ws,
            focusWorld.y - (focusPx.y - viewportHeightPx / 2.0) / ws,
            z,
        )
    }

    private fun applyCamera(x: Double, y: Double, zoom: Float) {
        val z = clampZoom(zoom)
        val ws = worldSizePxAt(z)
        val nextX = if (x.isNaN()) centerX else x
        val nextY = if (y.isNaN()) centerY else y
        centerX = clampAxis(nextX, mercatorBounds.left, mercatorBounds.right, viewportWidthPx / ws)
        centerY = clampAxis(nextY, mercatorBounds.top, mercatorBounds.bottom, viewportHeightPx / ws)
        this.zoom = z
    }

    companion object {
        const val DEFAULT_ANIMATION_MILLIS = 450
        const val ZOOM_ANIMATION_MILLIS = 280
        private const val FLING_FRICTION = 1.2f

        /**
         * Clamps one axis of the center. When the viewport span is at least the box span the box is
         * centered (letterboxed); otherwise the center keeps half a viewport away from each edge.
         */
        internal fun clampAxis(value: Double, min: Double, max: Double, viewportSpan: Double): Double {
            val span = max - min
            return if (viewportSpan >= span) {
                (min + max) / 2.0
            } else {
                value.coerceIn(min + viewportSpan / 2.0, max - viewportSpan / 2.0)
            }
        }

        /** Saves center, zoom, bounds and zoom limits across configuration changes. */
        val Saver: Saver<MapCameraState, Any> = listSaver<MapCameraState, Double>(
            save = {
                listOf(
                    it.center.lat, it.center.lng, it.zoom.toDouble(),
                    it.bounds.south, it.bounds.west, it.bounds.north, it.bounds.east,
                    it.minZoom.toDouble(), it.maxZoom.toDouble(),
                )
            },
            restore = {
                MapCameraState(
                    initialCenter = LatLng(it[0], it[1]),
                    initialZoom = it[2].toFloat(),
                    bounds = GeoBounds(south = it[3], west = it[4], north = it[5], east = it[6]),
                    minZoom = it[7].toFloat(),
                    maxZoom = it[8].toFloat(),
                )
            },
        )
    }
}

/** Remembers a [MapCameraState] that survives configuration changes and process death. */
@Composable
fun rememberMapCameraState(
    initialCenter: LatLng = JamshedpurBounds.DefaultCenter,
    initialZoom: Float = JamshedpurBounds.DEFAULT_ZOOM,
): MapCameraState = rememberSaveable(saver = MapCameraState.Saver) {
    MapCameraState(initialCenter = initialCenter, initialZoom = initialZoom)
}

/**
 * The camera frozen for one frame. All conversions use Double until the final screen pixel so
 * pins and tiles do not jitter at zoom 17.5.
 */
@Immutable
class MapProjection(
    val centerX: Double,
    val centerY: Double,
    val zoom: Float,
    val worldSizePx: Double,
    val viewportWidthPx: Int,
    val viewportHeightPx: Int,
    val density: Float,
) {
    private val halfWidth = viewportWidthPx / 2.0
    private val halfHeight = viewportHeightPx / 2.0

    fun worldToScreenX(x: Double): Float = ((x - centerX) * worldSizePx + halfWidth).toFloat()

    fun worldToScreenY(y: Double): Float = ((y - centerY) * worldSizePx + halfHeight).toFloat()

    fun worldToScreen(x: Double, y: Double): Offset = Offset(worldToScreenX(x), worldToScreenY(y))

    fun screenToWorld(offset: Offset): MercatorPoint = MercatorPoint(
        centerX + (offset.x - halfWidth) / worldSizePx,
        centerY + (offset.y - halfHeight) / worldSizePx,
    )

    fun latLngToScreen(latLng: LatLng): Offset =
        worldToScreen(WebMercator.lngToX(latLng.lng), WebMercator.latToY(latLng.lat))

    fun screenToLatLng(offset: Offset): LatLng = WebMercator.unproject(screenToWorld(offset))

    /** The part of the world currently on screen. */
    fun visibleWorldRect(): MercatorRect = MercatorRect(
        left = centerX - halfWidth / worldSizePx,
        top = centerY - halfHeight / worldSizePx,
        right = centerX + halfWidth / worldSizePx,
        bottom = centerY + halfHeight / worldSizePx,
    )

    /** [rect] in screen pixels. */
    fun worldToScreen(rect: MercatorRect): Rect = Rect(
        left = worldToScreenX(rect.left),
        top = worldToScreenY(rect.top),
        right = worldToScreenX(rect.right),
        bottom = worldToScreenY(rect.bottom),
    )

    /** Screen pixels covered by [meters] of ground at [lat]. */
    fun metersToPx(meters: Double, lat: Double): Float =
        (meters / WebMercator.metersPerDp(lat, zoom.toDouble()) * density).toFloat()
}
