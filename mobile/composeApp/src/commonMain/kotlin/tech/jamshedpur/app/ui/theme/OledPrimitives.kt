package tech.jamshedpur.app.ui.theme

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.ripple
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
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.text.font.FontWeight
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

/**
 * Rounded-square avatar on a muted tint chosen from [seedKey]. Pass a stable id (for example
 * the user id) as [seedKey] so two people with the same initials can get different tints.
 * Supply a localized description including presence when the avatar stands alone.
 */
@Composable
fun OledAvatar(
    initials: String,
    modifier: Modifier = Modifier,
    online: Boolean = false,
    size: Dp = 40.dp,
    description: String? = null,
    seedKey: String = initials,
    cutoutColor: Color = CanvasBlack,
) {
    val label = initials.trim().ifEmpty { "?" }
    val maxFont = (size.value * 0.4f).coerceIn(8f, 24f).sp
    Box(
        modifier.size(size).clearAndSetSemantics {
            if (description != null) contentDescription = description
        },
    ) {
        Box(
            Modifier.matchParentSize()
                .background(avatarTintFor(seedKey.trim().ifEmpty { label }), AvatarShape)
                .padding(size * 0.14f),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                text = label,
                color = TextPrimary,
                style = MessageAuthor,
                autoSize = TextAutoSize.StepBased(minFontSize = 6.sp, maxFontSize = maxFont),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (online) {
            // The ring of cutoutColor separates the dot from the tint and the background behind it.
            val dot = if (size <= 32.dp) 8.dp else 10.dp
            Box(
                Modifier.align(Alignment.BottomEnd)
                    .size(dot + PresenceCutout * 2)
                    .background(cutoutColor, CircleShape)
                    .padding(PresenceCutout)
                    .background(LocalJsrColors.current.online, CircleShape),
            )
        }
    }
}

private val PresenceCutout = 2.dp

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

/** Flat amber call to action. Disabled buttons switch to a neutral slate fill. */
@Composable
fun OledPrimaryButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    val content = if (enabled) CanvasBlack else TextMuted
    Box(
        modifier.sizeIn(minWidth = MinTouchTarget, minHeight = ButtonHeight)
            .clip(ButtonShape)
            .background(if (enabled) MoltenAmber else SurfaceHover)
            .clickable(
                interactionSource = null,
                indication = ripple(color = content),
                enabled = enabled,
                role = Role.Button,
                onClick = onClick,
            )
            .padding(horizontal = Lg, vertical = Md),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = ButtonLabel,
            color = content,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/** Quiet outlined action that sits below a primary button. */
@Composable
fun OledSecondaryButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    leading: (@Composable () -> Unit)? = null,
) {
    val content = if (enabled) TextPrimary else TextMuted
    Row(
        modifier.sizeIn(minWidth = MinTouchTarget, minHeight = ButtonHeight)
            .clip(ButtonShape)
            .border(1.dp, HairlineBorder, ButtonShape)
            .clickable(
                interactionSource = null,
                indication = ripple(color = TextPrimary),
                enabled = enabled,
                role = Role.Button,
                onClick = onClick,
            )
            .padding(horizontal = Lg, vertical = Md),
        horizontalArrangement = Arrangement.spacedBy(Md, Alignment.CenterHorizontally),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        leading?.invoke()
        Text(
            text = label,
            style = SecondaryButtonLabel,
            color = content,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

val ButtonHeight = 50.dp
private val SecondaryButtonLabel = ButtonLabel.copy(fontWeight = FontWeight.Medium)
val TextFieldHeight = 52.dp

/**
 * Filled single-surface input. There is no border at rest; focus adds a 1.5dp
 * [TextSecondary] outline and errors a [DangerCoral] one. The label, prefix and helper
 * are drawn inside the field's decoration so they share its semantics node, and a tap
 * on the label focuses the input.
 */
@Composable
fun JsrTextField(
    value: String,
    onValueChange: (String) -> Unit,
    modifier: Modifier = Modifier,
    label: String? = null,
    placeholder: String? = null,
    enabled: Boolean = true,
    isError: Boolean = false,
    prefix: String? = null,
    leadingIcon: ImageVector? = null,
    supportingText: String? = null,
    counterText: String? = null,
    singleLine: Boolean = true,
    maxLines: Int = if (singleLine) 1 else 6,
    keyboardOptions: KeyboardOptions = KeyboardOptions.Default,
    keyboardActions: KeyboardActions = KeyboardActions.Default,
    containerColor: Color = SurfaceSlate,
) {
    val interactions = remember { MutableInteractionSource() }
    val focused by interactions.collectIsFocusedAsState()
    val textStyle = MessageBody.copy(color = if (enabled) TextPrimary else TextSecondary)
    val outline = when {
        isError -> Modifier.border(1.5.dp, DangerCoral, InputShape)
        focused -> Modifier.border(1.5.dp, TextSecondary, InputShape)
        else -> Modifier
    }
    BasicTextField(
        value = value,
        onValueChange = onValueChange,
        modifier = modifier.fillMaxWidth(),
        enabled = enabled,
        textStyle = textStyle,
        keyboardOptions = keyboardOptions,
        keyboardActions = keyboardActions,
        singleLine = singleLine,
        maxLines = maxLines,
        interactionSource = interactions,
        cursorBrush = SolidColor(MoltenAmber),
        decorationBox = { input ->
            Column(Modifier.fillMaxWidth()) {
                if (label != null) {
                    Text(
                        label, Modifier.padding(bottom = Sm),
                        style = SupportingText, color = if (isError) DangerCoral else TextSecondary,
                        maxLines = 1, overflow = TextOverflow.Ellipsis,
                    )
                }
                Row(
                    Modifier.fillMaxWidth().heightIn(min = TextFieldHeight)
                        .background(containerColor, InputShape).then(outline)
                        .padding(horizontal = Lg, vertical = Md),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (leadingIcon != null) {
                        Icon(leadingIcon, null, Modifier.padding(end = Md).size(20.dp), tint = TextMuted)
                    }
                    if (prefix != null) {
                        Text(prefix, Modifier.padding(end = 2.dp), style = textStyle, color = TextMuted, maxLines = 1)
                    }
                    Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
                        if (value.isEmpty() && placeholder != null) {
                            Text(
                                placeholder, style = textStyle, color = TextMuted,
                                maxLines = 1, overflow = TextOverflow.Ellipsis,
                            )
                        }
                        input()
                    }
                }
                if (supportingText != null || counterText != null) {
                    Row(
                        Modifier.fillMaxWidth().padding(top = 6.dp),
                        horizontalArrangement = Arrangement.spacedBy(Sm),
                    ) {
                        Text(
                            supportingText.orEmpty(), Modifier.weight(1f),
                            style = TimestampMono, color = if (isError) DangerCoral else TextMuted,
                        )
                        if (counterText != null) {
                            Text(counterText, style = TimestampMono, color = TextMuted, maxLines = 1)
                        }
                    }
                }
            }
        },
    )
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
