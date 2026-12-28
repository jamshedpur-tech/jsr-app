package tech.jamshedpur.app.ui.media

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.RectangleShape
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import coil3.compose.AsyncImage
import coil3.compose.AsyncImagePainter
import coil3.compose.LocalPlatformContext
import coil3.request.ImageRequest
import kotlin.math.roundToInt
import tech.jamshedpur.app.ui.theme.BadgeLabel
import tech.jamshedpur.app.ui.theme.BubbleShape
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.ChannelHeader
import tech.jamshedpur.app.ui.theme.DangerCoral
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledShimmerModifier
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.Xs

/** Widest a media block gets; narrower parents (360dp phones) shrink it further. */
val MediaMaxWidth: Dp = 300.dp

/** Tallest any single image or grid cell is drawn inside a chat bubble. */
val MediaMaxHeight: Dp = 240.dp

private val TileGap = 3.dp
private val GridTileShape = RoundedCornerShape(Sm)
private const val GRID_COLUMNS = 2

/**
 * Image content of a chat bubble: one image at its (clamped) aspect ratio, or a compact
 * 2-column grid for several. Never exceeds the parent's width, [MediaMaxWidth] or, per image,
 * [MediaMaxHeight].
 *
 * Tapping a loaded tile calls [onOpen]; tapping a failed upload calls [onRetry]. A tile whose
 * download failed retries the load itself.
 */
@Composable
fun MediaAttachmentBubble(
    attachments: List<MediaAttachmentUi>,
    onOpen: (MediaAttachmentUi) -> Unit,
    onRetry: (MediaAttachmentUi) -> Unit,
    modifier: Modifier = Modifier,
    maxVisible: Int = 4,
) {
    if (attachments.isEmpty()) return
    if (attachments.size == 1) {
        val attachment = attachments.first()
        MediaTile(
            attachment = attachment,
            shape = BubbleShape,
            onOpen = { onOpen(attachment) },
            onRetry = { onRetry(attachment) },
            // heightIn before aspectRatio lets tall images fall back to a 240dp-high,
            // narrower box instead of growing past the cap or the parent's width.
            modifier = modifier
                .widthIn(max = MediaMaxWidth)
                .heightIn(max = MediaMaxHeight)
                .aspectRatio(attachment.displayAspectRatio),
        )
    } else {
        MediaGrid(
            attachments = attachments,
            maxVisible = maxVisible.coerceAtLeast(GRID_COLUMNS),
            onOpen = onOpen,
            onRetry = onRetry,
            modifier = modifier,
        )
    }
}

@Composable
private fun MediaGrid(
    attachments: List<MediaAttachmentUi>,
    maxVisible: Int,
    onOpen: (MediaAttachmentUi) -> Unit,
    onRetry: (MediaAttachmentUi) -> Unit,
    modifier: Modifier,
) {
    val visible = attachments.take(maxVisible)
    val hidden = attachments.size - visible.size
    Column(
        modifier.widthIn(max = MediaMaxWidth).fillMaxWidth().clip(BubbleShape),
        verticalArrangement = Arrangement.spacedBy(TileGap),
    ) {
        visible.chunked(GRID_COLUMNS).forEachIndexed { rowIndex, row ->
            Row(
                Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(TileGap),
            ) {
                // A lone last tile spans the row as a wide, short banner.
                val ratio = if (row.size == 1) MediaAttachmentUi.MAX_ASPECT_RATIO else 1f
                row.forEachIndexed { column, attachment ->
                    val isLast = rowIndex * GRID_COLUMNS + column == visible.lastIndex
                    MediaTile(
                        attachment = attachment,
                        shape = GridTileShape,
                        onOpen = { onOpen(attachment) },
                        onRetry = { onRetry(attachment) },
                        overflowCount = if (isLast) hidden else 0,
                        modifier = Modifier
                            .weight(1f)
                            .heightIn(max = MediaMaxHeight)
                            .aspectRatio(ratio),
                    )
                }
            }
        }
    }
}

@Composable
private fun MediaTile(
    attachment: MediaAttachmentUi,
    shape: Shape,
    onOpen: () -> Unit,
    onRetry: () -> Unit,
    modifier: Modifier = Modifier,
    overflowCount: Int = 0,
) {
    var reloadKey by remember(attachment.objectKey) { mutableIntStateOf(0) }
    var loadState by remember(attachment.objectKey) { mutableStateOf(MediaLoadState.Loading) }
    val loadFailed = loadState == MediaLoadState.Error && !attachment.isUploading
    val needsRetry = attachment.failed || loadFailed
    Box(
        modifier
            .clip(shape)
            .background(SurfaceSlate)
            .border(1.dp, if (needsRetry) DangerCoral.copy(alpha = 0.6f) else HairlineBorder, shape)
            .clickable(
                onClickLabel = when {
                    attachment.failed -> "Retry upload"
                    loadFailed -> "Retry loading image"
                    else -> "Open image"
                },
                role = Role.Button,
            ) {
                when {
                    attachment.failed -> onRetry()
                    loadFailed -> reloadKey++
                    else -> onOpen()
                }
            },
    ) {
        MediaImage(
            attachment = attachment,
            contentDescription = mediaDescription(attachment),
            contentScale = ContentScale.Crop,
            reloadKey = reloadKey,
            onLoadState = { loadState = it },
            modifier = Modifier.matchParentSize(),
        )
        when {
            needsRetry -> RetryOverlay(Modifier.matchParentSize())
            attachment.isUploading -> UploadProgressOverlay(
                progress = attachment.uploadProgress ?: 0f,
                modifier = Modifier.matchParentSize(),
            )
            overflowCount > 0 -> Box(
                Modifier.matchParentSize().background(CanvasBlack.copy(alpha = 0.55f)),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = "+$overflowCount",
                    style = ChannelHeader,
                    color = TextPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}

internal enum class MediaLoadState { Loading, Success, Error }

/**
 * [AsyncImage] with an OLED shimmer until the first frame decodes. The disk cache is keyed by
 * [MediaAttachmentUi.objectKey] so rotated pre-signed URLs reuse cached bytes. Bumping
 * [reloadKey] forces a fresh request after an error.
 */
@Composable
internal fun MediaImage(
    attachment: MediaAttachmentUi,
    contentDescription: String?,
    modifier: Modifier = Modifier,
    contentScale: ContentScale = ContentScale.Crop,
    reloadKey: Int = 0,
    onLoadState: (MediaLoadState) -> Unit = {},
) {
    val context = LocalPlatformContext.current
    val request = remember(context, attachment.url, attachment.objectKey, reloadKey) {
        ImageRequest.Builder(context)
            .data(attachment.url)
            .apply {
                if (attachment.objectKey.isNotBlank()) diskCacheKey(attachment.objectKey)
                if (reloadKey > 0) memoryCacheKeyExtra("jsr.reload", reloadKey.toString())
            }
            .build()
    }
    var showShimmer by remember(request) { mutableStateOf(true) }
    Box(modifier) {
        AsyncImage(
            model = request,
            contentDescription = contentDescription,
            modifier = Modifier.matchParentSize(),
            contentScale = contentScale,
            onState = { state ->
                val mapped = when (state) {
                    is AsyncImagePainter.State.Success -> MediaLoadState.Success
                    is AsyncImagePainter.State.Error -> MediaLoadState.Error
                    else -> MediaLoadState.Loading
                }
                showShimmer = mapped == MediaLoadState.Loading
                onLoadState(mapped)
            },
        )
        if (showShimmer) {
            Box(Modifier.matchParentSize().OledShimmerModifier(RectangleShape))
        }
    }
}

/** Dimmed scrim with a MoltenAmber determinate ring while the WebP upload runs. */
@Composable
internal fun UploadProgressOverlay(
    progress: Float,
    modifier: Modifier = Modifier,
    ringSize: Dp = 44.dp,
    showPercent: Boolean = true,
) {
    val target = progress.coerceIn(0f, 1f)
    val animated by animateFloatAsState(target, tween(220), label = "Upload progress")
    Box(
        modifier.background(CanvasBlack.copy(alpha = 0.45f)),
        contentAlignment = Alignment.Center,
    ) {
        CircularProgressIndicator(
            progress = { animated },
            modifier = Modifier.size(ringSize),
            color = MoltenAmber,
            strokeWidth = 3.dp,
            trackColor = HairlineBorder,
            strokeCap = StrokeCap.Round,
        )
        if (showPercent) {
            // Fixed inner box so 1.3x font scaling shrinks the label instead of
            // spilling past the ring.
            Box(Modifier.size(ringSize - 12.dp), contentAlignment = Alignment.Center) {
                Text(
                    text = "${(target * 100).roundToInt()}%",
                    modifier = Modifier.fillMaxWidth(),
                    style = BadgeLabel,
                    color = TextPrimary,
                    textAlign = TextAlign.Center,
                    autoSize = TextAutoSize.StepBased(minFontSize = 7.sp, maxFontSize = 12.sp),
                    maxLines = 1,
                )
            }
        }
    }
}

@Composable
internal fun RetryOverlay(modifier: Modifier = Modifier) {
    Column(
        modifier.background(CanvasBlack.copy(alpha = 0.6f)).padding(Xs),
        verticalArrangement = Arrangement.spacedBy(Xs, Alignment.CenterVertically),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Box(
            Modifier.size(40.dp).background(DangerCoral.copy(alpha = 0.16f), CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = JsrIcons.ErrorRetry,
                contentDescription = null,
                modifier = Modifier.size(22.dp),
                tint = DangerCoral,
            )
        }
        Text(
            text = "Tap to retry",
            style = BadgeLabel,
            color = DangerCoral,
            textAlign = TextAlign.Center,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

internal fun mediaDescription(attachment: MediaAttachmentUi): String = buildString {
    append("Image")
    attachment.dimensionsLabel?.let { append(", ").append(it) }
    append(", ").append(attachment.sizeLabel)
}
