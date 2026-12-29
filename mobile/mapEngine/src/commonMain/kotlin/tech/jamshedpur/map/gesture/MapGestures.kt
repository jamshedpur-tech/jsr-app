package tech.jamshedpur.map.gesture

import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateCentroid
import androidx.compose.foundation.gestures.calculateCentroidSize
import androidx.compose.foundation.gestures.calculatePan
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.waitForUpOrCancellation
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.isSpecified
import androidx.compose.ui.input.pointer.AwaitPointerEventScope
import androidx.compose.ui.input.pointer.PointerEvent
import androidx.compose.ui.input.pointer.PointerInputChange
import androidx.compose.ui.input.pointer.PointerInputScope
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.input.pointer.positionChanged
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.ui.unit.dp
import kotlin.math.abs
import kotlin.math.hypot
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import tech.jamshedpur.map.camera.MapCameraState

/** Fling speeds below this (dp/s) are ignored so a careful drag does not drift. */
private const val MIN_FLING_DP_PER_SEC = 120f

/** Fling speeds are capped at this (dp/s). */
private const val MAX_FLING_DP_PER_SEC = 8_000f

/** A two-finger touch shorter than this, without movement past slop, is a two-finger tap. */
private const val TWO_FINGER_TAP_TIMEOUT_MS = 300L

/**
 * Map gesture detector built on [awaitEachGesture]:
 *
 * - one-finger pan, then a velocity-tracked fling that decays and is clamped every frame;
 * - pinch zoom around the centroid, combined with pan;
 * - double-tap: zoom in by 1 around the tap; two-finger tap: zoom out by 1;
 * - single tap and long press report the touch position in px.
 *
 * Camera animations launch in [animationScope], which must carry a frame clock (use
 * `rememberCoroutineScope()`). A new touch cancels any running camera animation.
 *
 * Single taps normally wait for the double-tap timeout. When [isImmediateTap] returns true for
 * the position (for example over a marker), [onTap] fires on finger up instead.
 */
suspend fun PointerInputScope.detectMapGestures(
    cameraState: MapCameraState,
    animationScope: CoroutineScope,
    isImmediateTap: (Offset) -> Boolean = { false },
    onTap: (Offset) -> Unit = {},
    onLongPress: (Offset) -> Unit = {},
) {
    val minFlingPx = MIN_FLING_DP_PER_SEC.dp.toPx()
    val maxFlingPx = MAX_FLING_DP_PER_SEC.dp.toPx()
    awaitEachGesture {
        val down = awaitFirstDown(requireUnconsumed = false)
        animationScope.launch { cameraState.stopAnimation() }
        val tracker = VelocityTracker()
        tracker.addPosition(down.uptimeMillis, down.position)
        val touchSlop = viewConfiguration.touchSlop

        val phase = withTimeoutOrNull(viewConfiguration.longPressTimeoutMillis) {
            awaitTapOrTransformStart(down, touchSlop, tracker)
        }

        when (phase) {
            null -> {
                onLongPress(down.position)
                consumeUntilAllUp()
            }

            is TapPhase.Up -> {
                if (isImmediateTap(phase.position)) {
                    onTap(phase.position)
                } else {
                    val secondDown = withTimeoutOrNull(viewConfiguration.doubleTapTimeoutMillis) {
                        awaitFirstDown(requireUnconsumed = false)
                    }
                    if (secondDown == null) {
                        onTap(phase.position)
                    } else {
                        val secondUp = waitForUpOrCancellation()
                        if (secondUp != null) {
                            secondUp.consume()
                            val focus = secondUp.position
                            animationScope.launch { cameraState.zoomBy(1f, focus) }
                        }
                    }
                }
            }

            is TapPhase.Transform -> {
                if (phase.initialPan != Offset.Zero) {
                    cameraState.panBy(phase.initialPan.x, phase.initialPan.y)
                }
                val result = trackTransform(
                    cameraState = cameraState,
                    tracker = tracker,
                    pastSlop = phase.initialPan != Offset.Zero,
                    touchSlop = touchSlop,
                    startPosition = phase.position,
                    initialPointers = phase.pointers,
                    initialCentroid = phase.centroid,
                )
                if (result.pastSlop) {
                    val velocity = tracker.calculateVelocity()
                    val speed = hypot(velocity.x, velocity.y)
                    if (speed >= minFlingPx) {
                        val factor = if (speed > maxFlingPx) maxFlingPx / speed else 1f
                        val vx = velocity.x * factor
                        val vy = velocity.y * factor
                        animationScope.launch { cameraState.fling(vx, vy) }
                    }
                } else if (
                    result.maxPointers >= 2 &&
                    result.endMillis - down.uptimeMillis <= TWO_FINGER_TAP_TIMEOUT_MS
                ) {
                    val focus = result.lastCentroid.takeIf { it.isSpecified }
                    animationScope.launch { cameraState.zoomBy(-1f, focus) }
                }
            }

            TapPhase.Cancelled -> Unit
        }
    }
}

private sealed interface TapPhase {
    /** The only finger lifted before slop or the long-press timeout. */
    class Up(val position: Offset) : TapPhase

    /**
     * Pan/zoom has started: one finger moved past slop ([initialPan] holds the movement so far)
     * or a second finger landed ([initialPan] is zero and slop still applies).
     *
     * [pointers] and [centroid] describe the event that started the transform. They carry the
     * second finger's down into [trackTransform], which only sees later events: without them a
     * stationary two-finger tap (second finger down, then up) would look like one finger.
     */
    class Transform(
        val initialPan: Offset,
        val position: Offset,
        val pointers: Int,
        val centroid: Offset,
    ) : TapPhase

    /** Someone else consumed the stream. */
    data object Cancelled : TapPhase
}

private class TransformResult(
    val pastSlop: Boolean,
    val maxPointers: Int,
    val lastCentroid: Offset,
    val endMillis: Long,
)

private suspend fun AwaitPointerEventScope.awaitTapOrTransformStart(
    down: PointerInputChange,
    touchSlop: Float,
    tracker: VelocityTracker,
): TapPhase {
    var pan = Offset.Zero
    while (true) {
        val event = awaitPointerEvent()
        val change = event.changes.firstOrNull { it.id == down.id } ?: return TapPhase.Cancelled
        val pressed = event.changes.count { it.pressed }
        if (pressed > 1) {
            return TapPhase.Transform(Offset.Zero, change.position, pressed, event.pressedCentroid())
        }
        tracker.addPosition(change.uptimeMillis, change.position)
        if (!change.pressed) {
            change.consume()
            return TapPhase.Up(change.position)
        }
        if (change.isConsumed) return TapPhase.Cancelled
        pan += change.positionChange()
        if (pan.getDistance() > touchSlop) {
            change.consume()
            return TapPhase.Transform(pan, change.position, pointers = 1, centroid = Offset.Unspecified)
        }
    }
}

private suspend fun AwaitPointerEventScope.trackTransform(
    cameraState: MapCameraState,
    tracker: VelocityTracker,
    pastSlop: Boolean,
    touchSlop: Float,
    startPosition: Offset,
    initialPointers: Int,
    initialCentroid: Offset,
): TransformResult {
    var isPastSlop = pastSlop
    var zoomSinceDown = 1f
    var panSinceDown = Offset.Zero
    var maxPointers = initialPointers
    var lastCentroid = initialCentroid
    var endMillis = 0L
    // Virtual single-finger position for the velocity tracker. Integrating the centroid pan
    // keeps it continuous when fingers are added or lifted mid-gesture.
    var trackerPosition = startPosition

    while (true) {
        val event = awaitPointerEvent()
        val pressed = event.changes.count { it.pressed }
        if (pressed > maxPointers) maxPointers = pressed
        var time = endMillis
        for (change in event.changes) if (change.uptimeMillis > time) time = change.uptimeMillis
        endMillis = time
        if (pressed == 0) break

        val zoomChange = event.calculateZoom()
        val panChange = event.calculatePan()
        val centroid = event.calculateCentroid(useCurrent = true)
        // Only multi-finger centroids: when a finger lifts, the centroid of the one left would
        // move the two-finger-tap focus off the midpoint.
        if (pressed >= 2 && centroid.isSpecified) lastCentroid = centroid

        if (!isPastSlop) {
            zoomSinceDown *= zoomChange
            panSinceDown += panChange
            val centroidSize = event.calculateCentroidSize(useCurrent = false)
            val zoomMotion = abs(1f - zoomSinceDown) * centroidSize
            if (zoomMotion > touchSlop || panSinceDown.getDistance() > touchSlop) isPastSlop = true
        }

        if (isPastSlop) {
            if (centroid.isSpecified && (zoomChange != 1f || panChange != Offset.Zero)) {
                cameraState.transform(panChange, zoomChange, centroid)
            }
            for (change in event.changes) if (change.positionChanged()) change.consume()
        }

        trackerPosition += panChange
        tracker.addPosition(time, trackerPosition)
    }
    return TransformResult(isPastSlop, maxPointers, lastCentroid, endMillis)
}

/**
 * Mean position of the pressed pointers, including ones that went down in this event
 * ([calculateCentroid] skips those because they were not pressed before).
 */
private fun PointerEvent.pressedCentroid(): Offset {
    var sum = Offset.Zero
    var count = 0
    for (change in changes) {
        if (change.pressed) {
            sum += change.position
            count++
        }
    }
    return if (count == 0) Offset.Unspecified else sum / count.toFloat()
}

private suspend fun AwaitPointerEventScope.consumeUntilAllUp() {
    do {
        val event = awaitPointerEvent()
        for (change in event.changes) change.consume()
    } while (event.changes.any { it.pressed })
}
