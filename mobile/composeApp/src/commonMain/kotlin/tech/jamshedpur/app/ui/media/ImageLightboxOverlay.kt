package tech.jamshedpur.app.ui.media

import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.animate
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.OledIconButton
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.TimestampMono
import tech.jamshedpur.app.ui.theme.Xs

private const val MIN_SCALE = 1f
private const val MAX_SCALE = 4f
private const val DOUBLE_TAP_SCALE = 2.5f
private val ZoomSpec = tween<Float>(durationMillis = 260, easing = FastOutSlowInEasing)

/**
 * Full-screen `#000000` viewer for one attachment with pinch-to-zoom (1x..4x), panning bounded
 * to the image edges and a double-tap zoom toggle.
 *
 * Render it as the top-most layer of the app root so it covers the system bars; it swallows
 * all pointer input so nothing underneath reacts. The host owns back navigation and should
 * call [onDismiss] on system back.
 */
@Composable
fun ImageLightboxOverlay(
    attachment: MediaAttachmentUi,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val key = attachment.objectKey.ifEmpty { attachment.url }
    var scale by remember(key) { mutableFloatStateOf(MIN_SCALE) }
    var offset by remember(key) { mutableStateOf(Offset.Zero) }
    var viewport by remember { mutableStateOf(IntSize.Zero) }
    var reloadKey by remember(key) { mutableIntStateOf(0) }
    var loadState by remember(key) { mutableStateOf(MediaLoadState.Loading) }
    var zoomJob by remember { mutableStateOf<Job?>(null) }
    val scope = rememberCoroutineScope()
    val ratio = attachment.intrinsicAspectRatio

    // Largest translation that keeps the scaled, letterboxed image covering the viewport.
    fun clampOffset(candidate: Offset, atScale: Float): Offset {
        val width = viewport.width.toFloat()
        val height = viewport.height.toFloat()
        if (width <= 0f || height <= 0f) return Offset.Zero
        val fittedWidth = if (width / height > ratio) height * ratio else width
        val fittedHeight = if (width / height > ratio) height else width / ratio
        val maxX = ((fittedWidth * atScale - width) / 2f).coerceAtLeast(0f)
        val maxY = ((fittedHeight * atScale - height) / 2f).coerceAtLeast(0f)
        return Offset(candidate.x.coerceIn(-maxX, maxX), candidate.y.coerceIn(-maxY, maxY))
    }

    // Offset that keeps the content under [focus] (relative to the viewport centre) in place.
    fun offsetFor(focus: Offset, fromScale: Float, toScale: Float): Offset =
        focus - (focus - offset) * (toScale / fromScale)

    fun animateTo(targetScale: Float, targetOffset: Offset) {
        val startScale = scale
        val startOffset = offset
        zoomJob?.cancel()
        zoomJob = scope.launch {
            animate(initialValue = 0f, targetValue = 1f, animationSpec = ZoomSpec) { t, _ ->
                scale = startScale + (targetScale - startScale) * t
                offset = startOffset + (targetOffset - startOffset) * t
            }
        }
    }

    Box(
        modifier
            .fillMaxSize()
            .background(CanvasBlack)
            // Mark the whole overlay as hit so taps never reach the chat underneath.
            .pointerInput(Unit) { awaitEachGesture { awaitFirstDown(requireUnconsumed = false) } },
    ) {
        Box(
            Modifier
                .fillMaxSize()
                .navigationBarsPadding()
                .onSizeChanged {
                    viewport = it
                    offset = clampOffset(offset, scale)
                }
                .pointerInput(key, ratio) {
                    detectTapGestures(
                        onDoubleTap = { tap ->
                            if (scale > MIN_SCALE + 0.05f) {
                                animateTo(MIN_SCALE, Offset.Zero)
                            } else {
                                val focus = tap - Offset(size.width / 2f, size.height / 2f)
                                val target = offsetFor(focus, scale, DOUBLE_TAP_SCALE)
                                animateTo(DOUBLE_TAP_SCALE, clampOffset(target, DOUBLE_TAP_SCALE))
                            }
                        },
                    )
                }
                .pointerInput(key, ratio) {
                    detectTransformGestures { centroid, pan, zoom, _ ->
                        zoomJob?.cancel()
                        val center = Offset(size.width / 2f, size.height / 2f)
                        val newScale = (scale * zoom).coerceIn(MIN_SCALE, MAX_SCALE)
                        val zoomed = offsetFor(centroid - center, scale, newScale)
                        scale = newScale
                        offset = clampOffset(zoomed + pan, newScale)
                    }
                },
            contentAlignment = Alignment.Center,
        ) {
            MediaImage(
                attachment = attachment,
                contentDescription = mediaDescription(attachment),
                contentScale = ContentScale.Fit,
                reloadKey = reloadKey,
                onLoadState = { loadState = it },
                modifier = Modifier
                    .aspectRatio(ratio)
                    .graphicsLayer {
                        scaleX = scale
                        scaleY = scale
                        translationX = offset.x
                        translationY = offset.y
                    },
            )
            if (loadState == MediaLoadState.Error) {
                RetryOverlay(
                    Modifier
                        .size(width = 160.dp, height = 112.dp)
                        .clickable(onClickLabel = "Retry loading image", role = Role.Button) {
                            reloadKey++
                        },
                )
            }
        }

        LightboxTopBar(
            attachment = attachment,
            onDismiss = onDismiss,
            modifier = Modifier.align(Alignment.TopCenter),
        )
    }
}

@Composable
private fun LightboxTopBar(
    attachment: MediaAttachmentUi,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Row(
        modifier
            .fillMaxWidth()
            .background(CanvasBlack.copy(alpha = 0.72f))
            .statusBarsPadding()
            .padding(horizontal = Xs, vertical = Xs),
        horizontalArrangement = Arrangement.spacedBy(Sm),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        OledIconButton(
            icon = JsrIcons.Close,
            contentDescription = "Close image",
            onClick = onDismiss,
            tint = TextPrimary,
        )
        Column(Modifier.weight(1f).padding(end = Sm)) {
            Text(
                text = attachment.dimensionsLabel ?: attachment.formatLabel,
                style = MessageAuthor,
                color = TextPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                text = "${attachment.sizeLabel} · ${attachment.formatLabel}",
                style = TimestampMono,
                color = TextSecondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
    }
}
