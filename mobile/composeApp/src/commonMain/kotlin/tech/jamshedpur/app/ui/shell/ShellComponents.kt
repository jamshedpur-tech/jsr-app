package tech.jamshedpur.app.ui.shell

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.SheetState
import androidx.compose.material3.SheetValue
import androidx.compose.material3.Text
import androidx.compose.material3.rememberBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.State
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.isSpecified
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import tech.jamshedpur.app.ui.theme.BadgeLabel
import tech.jamshedpur.app.ui.theme.ButtonLabel
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.CardShape
import tech.jamshedpur.app.ui.theme.DangerCoral
import tech.jamshedpur.app.ui.theme.ElectricCyan
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.PillShape
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SurfaceHover
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.Xs

/** Amber mention counter. [outline] punches the badge out of busy backgrounds such as rail icons. */
@Composable
internal fun MentionBadge(
    count: Int,
    modifier: Modifier = Modifier,
    outline: Color = Color.Unspecified,
) {
    val punched = if (outline.isSpecified) {
        Modifier.background(outline, PillShape).padding(2.dp)
    } else {
        Modifier
    }
    Box(
        modifier
            .then(punched)
            .defaultMinSize(minWidth = 18.dp, minHeight = 18.dp)
            .background(MoltenAmber, PillShape)
            .padding(horizontal = 5.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = formatBadgeCount(count),
            style = BadgeLabel,
            fontWeight = FontWeight.Bold,
            color = CanvasBlack,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

internal fun connectionColor(status: ConnectionStatus): Color = when (status) {
    ConnectionStatus.Online -> ElectricCyan
    ConnectionStatus.Connecting -> MoltenAmber
    ConnectionStatus.Offline -> DangerCoral
}

internal fun defaultConnectionLabel(status: ConnectionStatus): String = when (status) {
    ConnectionStatus.Online -> "Connected"
    ConnectionStatus.Connecting -> "Reconnecting…"
    ConnectionStatus.Offline -> "Offline"
}

/** Socket status dot. Pulses while reconnecting; the pulse only invalidates the layer. */
@Composable
internal fun ConnectionDot(
    status: ConnectionStatus,
    modifier: Modifier = Modifier,
) {
    val pulse: State<Float>? = if (status == ConnectionStatus.Connecting) {
        rememberInfiniteTransition(label = "ConnectionPulse").animateFloat(
            initialValue = 0.35f,
            targetValue = 1f,
            animationSpec = infiniteRepeatable(tween(durationMillis = 700), RepeatMode.Reverse),
            label = "ConnectionPulseAlpha",
        )
    } else {
        null
    }
    Box(
        modifier
            .size(10.dp)
            .graphicsLayer { alpha = pulse?.value ?: 1f }
            .background(connectionColor(status), CircleShape),
    )
}

/** Outlined 48dp action for secondary choices next to an [tech.jamshedpur.app.ui.theme.OledPrimaryButton]. */
@Composable
internal fun OledSecondaryButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    icon: ImageVector? = null,
    enabled: Boolean = true,
) {
    Row(
        modifier
            .heightIn(min = MinTouchTarget)
            .clip(CardShape)
            .border(1.dp, HairlineBorder, CardShape)
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .graphicsLayer { alpha = if (enabled) 1f else 0.45f }
            .padding(horizontal = Lg, vertical = Sm),
        horizontalArrangement = Arrangement.spacedBy(Sm, Alignment.CenterHorizontally),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (icon != null) {
            Icon(icon, contentDescription = null, modifier = Modifier.size(20.dp), tint = TextPrimary)
        }
        Text(
            text = label,
            style = ButtonLabel,
            color = TextPrimary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/** One option of a pill-shaped segmented control. Must be placed in a `selectableGroup()`. */
@Composable
internal fun SegmentOption(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    role: Role = Role.Tab,
) {
    Box(
        modifier
            .heightIn(min = MinTouchTarget)
            .clip(PillShape)
            .background(if (selected) SurfaceHover else Color.Transparent)
            .selectable(selected = selected, role = role, onClick = onClick)
            .padding(horizontal = Sm, vertical = Xs),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = MessageAuthor.copy(fontSize = 14.sp),
            color = if (selected) MoltenAmber else TextSecondary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/** Sheet state that opens fully expanded (no half-height stop), for short forms that need the IME. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun rememberExpandedOnlySheetState(): SheetState = rememberBottomSheetState(
    initialValue = SheetValue.Hidden,
    enabledValues = setOf(SheetValue.Hidden, SheetValue.Expanded),
)
