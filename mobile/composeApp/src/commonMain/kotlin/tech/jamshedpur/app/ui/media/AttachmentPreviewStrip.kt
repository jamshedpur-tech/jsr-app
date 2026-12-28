package tech.jamshedpur.app.ui.media

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import tech.jamshedpur.app.ui.theme.BadgeLabel
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.DangerCoral
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.PillShape
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SurfaceHover
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.Xs

private val ThumbSize = 72.dp

/** Extra space above and at the end of the thumbnail for the remove badge. */
private val BadgeOverhang = 12.dp
private val ThumbShape = RoundedCornerShape(10.dp)
private val RemoveBadgeSize = 22.dp

/**
 * Horizontal row of pending image thumbnails shown above the message composer. Each item has a
 * remove badge with a 48dp touch target and a size badge ("WebP · 184 KB") so the user sees the
 * compressed payload before sending. Renders nothing when [attachments] is empty.
 *
 * [onRetry], when set, makes a failed thumbnail tappable to restart its upload.
 */
@Composable
fun AttachmentPreviewStrip(
    attachments: List<MediaAttachmentUi>,
    onRemove: (MediaAttachmentUi) -> Unit,
    modifier: Modifier = Modifier,
    onRetry: ((MediaAttachmentUi) -> Unit)? = null,
) {
    if (attachments.isEmpty()) return
    LazyRow(
        modifier = modifier.fillMaxWidth(),
        contentPadding = PaddingValues(horizontal = Sm, vertical = Xs),
        horizontalArrangement = Arrangement.spacedBy(Xs),
    ) {
        items(
            items = attachments,
            key = { it.objectKey.ifEmpty { it.url } },
            contentType = { "pending_image" },
        ) { attachment ->
            PendingThumbnail(
                attachment = attachment,
                onRemove = { onRemove(attachment) },
                onRetry = onRetry?.let { retry -> { retry(attachment) } },
            )
        }
    }
}

@Composable
private fun PendingThumbnail(
    attachment: MediaAttachmentUi,
    onRemove: () -> Unit,
    onRetry: (() -> Unit)?,
) {
    val retryable = attachment.failed && onRetry != null
    // Reserve a separate column for Remove when the whole thumbnail handles Retry.
    val endSpace = if (retryable) Xs + MinTouchTarget else BadgeOverhang
    Box(Modifier.size(width = ThumbSize + endSpace, height = ThumbSize + BadgeOverhang)) {
        Box(
            Modifier
                .align(Alignment.BottomStart)
                .size(ThumbSize)
                .clip(ThumbShape)
                .background(SurfaceSlate)
                .border(
                    1.dp,
                    if (attachment.failed) DangerCoral.copy(alpha = 0.7f) else HairlineBorder,
                    ThumbShape,
                )
                .then(
                    if (retryable) {
                        Modifier.clickable(
                            onClickLabel = "Retry upload",
                            role = Role.Button,
                            onClick = onRetry,
                        )
                    } else {
                        Modifier
                    },
                ),
        ) {
            MediaImage(
                attachment = attachment,
                contentDescription = "Pending " + mediaDescription(attachment).lowercase(),
                contentScale = ContentScale.Crop,
                modifier = Modifier.matchParentSize(),
            )
            when {
                attachment.failed -> Box(
                    Modifier.matchParentSize().background(CanvasBlack.copy(alpha = 0.55f)),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = JsrIcons.ErrorRetry,
                        contentDescription = "Upload failed",
                        modifier = Modifier.size(22.dp),
                        tint = DangerCoral,
                    )
                }
                attachment.isUploading -> UploadProgressOverlay(
                    progress = attachment.uploadProgress ?: 0f,
                    modifier = Modifier.matchParentSize(),
                    ringSize = 30.dp,
                    showPercent = false,
                )
            }
            SizeBadge(attachment, Modifier.align(Alignment.BottomCenter).padding(3.dp))
        }

        Box(
            Modifier
                .align(Alignment.TopEnd)
                .size(MinTouchTarget)
                .clickable(onClickLabel = "Remove image", role = Role.Button, onClick = onRemove),
            contentAlignment = Alignment.Center,
        ) {
            Box(
                Modifier
                    .size(RemoveBadgeSize)
                    .background(SurfaceHover, CircleShape)
                    .border(1.dp, HairlineBorder, CircleShape),
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = JsrIcons.Close,
                    contentDescription = "Remove image",
                    modifier = Modifier.size(12.dp),
                    tint = TextPrimary,
                )
            }
        }
    }
}

@Composable
private fun SizeBadge(attachment: MediaAttachmentUi, modifier: Modifier = Modifier) {
    val label = if (attachment.isWebp) {
        "WebP · ${attachment.sizeLabel}"
    } else {
        attachment.sizeLabel
    }
    Box(
        modifier
            .background(CanvasBlack.copy(alpha = 0.72f), PillShape)
            .padding(horizontal = 5.dp, vertical = 1.dp),
    ) {
        Text(
            text = label,
            style = BadgeLabel,
            color = TextPrimary,
            autoSize = TextAutoSize.StepBased(minFontSize = 7.sp, maxFontSize = 10.sp),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
