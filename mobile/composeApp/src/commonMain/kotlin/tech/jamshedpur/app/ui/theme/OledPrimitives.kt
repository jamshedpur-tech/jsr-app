package tech.jamshedpur.app.ui.theme

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

@Composable
fun OledCard(
    modifier: Modifier = Modifier,
    content: @Composable ColumnScope.() -> Unit,
) {
    val colors = LocalJsrColors.current
    Surface(
        modifier = modifier,
        shape = CardShape,
        color = colors.card,
        contentColor = TextPrimary,
        border = BorderStroke(1.dp, colors.hairline),
    ) {
        Column(Modifier.padding(Lg), content = content)
    }
}

enum class BadgeKind { Local, College, Dev, Slowmode }

@Composable
fun OledPillBadge(
    label: String,
    kind: BadgeKind,
    modifier: Modifier = Modifier,
) {
    val colors = LocalJsrColors.current
    val accent = when (kind) {
        BadgeKind.Local -> colors.mention
        BadgeKind.College -> colors.success
        BadgeKind.Dev -> colors.online
        BadgeKind.Slowmode -> colors.warning
    }
    val background = when (kind) {
        BadgeKind.Local -> colors.mentionGlow
        BadgeKind.Dev -> colors.onlineGlow
        else -> accent.copy(alpha = 0.15f)
    }
    Row(
        modifier.background(background, PillShape).padding(horizontal = Sm, vertical = Xs),
        horizontalArrangement = Arrangement.spacedBy(Xs),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(
            if (kind == BadgeKind.Slowmode) JsrIcons.ClockPending else JsrIcons.VerifiedBadge,
            contentDescription = null,
            modifier = Modifier.size(Lg),
            tint = accent,
        )
        Text(
            text = label,
            style = BadgeLabel,
            color = accent,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

private val avatarBrush = Brush.linearGradient(listOf(MoltenAmber, WarningGold))
private val buttonBrush = Brush.horizontalGradient(listOf(MoltenAmber, Color(0xFFFFB15A)))

/** Supply a localized description including presence when the avatar stands alone. */
@Composable
fun OledAvatar(
    initials: String,
    modifier: Modifier = Modifier,
    online: Boolean = false,
    size: Dp = 40.dp,
    description: String? = null,
) {
    val ring = if (online) {
        Modifier.border(2.dp, LocalJsrColors.current.online, CircleShape).padding(Xs)
    } else {
        Modifier
    }
    Box(
        modifier.size(size).clearAndSetSemantics {
            if (description != null) contentDescription = description
        }.then(ring).background(avatarBrush, CircleShape).padding(Xs),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = initials.trim().ifEmpty { "?" },
            color = CanvasBlack,
            style = MessageAuthor,
            autoSize = TextAutoSize.StepBased(minFontSize = 6.sp, maxFontSize = 16.sp),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/** Replaces the content with a skeleton. Progress invalidates drawing only. */
@Composable
fun Modifier.OledShimmerModifier(shape: Shape = BubbleShape): Modifier {
    val colors = LocalJsrColors.current
    val transition = rememberInfiniteTransition(label = "Skeleton")
    val progress by transition.animateFloat(
        initialValue = 0f,
        targetValue = 1f,
        animationSpec = infiniteRepeatable(tween(1300, easing = LinearEasing)),
        label = "Highlight",
    )
    return clearAndSetSemantics {}.clip(shape).drawWithCache {
        val band = size.width * 0.65f
        val highlight = Brush.horizontalGradient(
            listOf(colors.card, colors.hairline, colors.card),
            endX = band.coerceAtLeast(1f),
        )
        onDrawWithContent {
            drawRect(colors.card)
            val left = (size.width + band) * progress - band
            translate(left = left) {
                drawRect(highlight, size = size.copy(width = band))
            }
        }
    }
}

@Composable
fun OledPrimaryButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    val interactions = remember { MutableInteractionSource() }
    val pressed by interactions.collectIsPressedAsState()
    val scale by animateFloatAsState(
        targetValue = if (pressed) 0.97f else 1f,
        animationSpec = tween(100),
        label = "Button press",
    )
    Box(
        modifier.sizeIn(minWidth = MinTouchTarget, minHeight = MinTouchTarget)
            .clickable(
                interactionSource = interactions,
                indication = null,
                enabled = enabled,
                role = Role.Button,
                onClick = onClick,
            )
            .graphicsLayer {
                scaleX = scale
                scaleY = scale
                alpha = if (enabled) 1f else 0.45f
            }
            .background(buttonBrush, CardShape)
            .padding(horizontal = Lg, vertical = Sm),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = ButtonLabel,
            color = CanvasBlack,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
fun OledIconButton(
    icon: ImageVector,
    contentDescription: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    tint: Color = LocalContentColor.current,
) {
    IconButton(
        onClick = onClick,
        modifier = modifier.size(MinTouchTarget),
        enabled = enabled,
    ) {
        Icon(
            imageVector = icon,
            contentDescription = contentDescription,
            modifier = Modifier.size(Xl),
            tint = if (enabled) tint else LocalJsrColors.current.muted,
        )
    }
}
