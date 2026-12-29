package tech.jamshedpur.app.ui.radar

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.BottomSheetDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import tech.jamshedpur.app.ui.shell.rememberExpandedOnlySheetState
import tech.jamshedpur.app.ui.theme.BadgeLabel
import tech.jamshedpur.app.ui.theme.ButtonLabel
import tech.jamshedpur.app.ui.theme.ButtonShape
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.ChannelHeader
import tech.jamshedpur.app.ui.theme.DangerCoral
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageBody
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.OledSecondaryButton
import tech.jamshedpur.app.ui.theme.PillShape
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SupportingText
import tech.jamshedpur.app.ui.theme.SurfaceHover
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextMuted
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.Xl
import tech.jamshedpur.app.ui.theme.Xs

/**
 * Details for one Radar pin. Votes are hidden for permanent landmarks and disabled on your own or
 * not-yet-published pins. The linked channel opens directly when its community is joined;
 * otherwise "Discover community" offers to join it first.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PinDetailSheet(
    pin: RadarPinUi,
    nowMs: Long,
    onDismissRequest: () -> Unit,
    onVote: (value: Int) -> Unit,
    onOpenChannel: () -> Unit,
    onDiscoverCommunity: () -> Unit,
    onDelete: () -> Unit,
    onRetry: () -> Unit,
    onReport: () -> Unit,
) {
    ModalBottomSheet(
        onDismissRequest = onDismissRequest,
        sheetState = rememberExpandedOnlySheetState(),
        containerColor = SurfaceSlate,
        contentColor = TextPrimary,
        tonalElevation = 0.dp,
        scrimColor = CanvasBlack.copy(alpha = 0.6f),
        dragHandle = { BottomSheetDefaults.DragHandle(color = HairlineBorder) },
    ) {
        Column(
            Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(start = Lg, end = Lg, bottom = Xl),
            verticalArrangement = Arrangement.spacedBy(Md),
        ) {
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(Sm),
                verticalArrangement = Arrangement.spacedBy(Xs),
                itemVerticalAlignment = Alignment.CenterVertically,
            ) {
                CategoryPill(pin.category)
                when {
                    pin.isFailed -> StatusLabel("Not posted", DangerCoral)
                    pin.isPending -> StatusLabel("Posting…", TextMuted)
                }
            }
            Text(
                pin.title,
                Modifier.semantics { heading() },
                style = ChannelHeader,
                color = TextPrimary,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
            if (pin.description.isNotBlank()) {
                Text(
                    pin.description,
                    style = MessageBody,
                    color = TextSecondary,
                    maxLines = 6,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                if (pin.authorName.isNotBlank()) {
                    Text(
                        if (pin.isOwn) "Posted by you" else "Posted by ${pin.authorName}",
                        style = SupportingText,
                        color = TextSecondary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                Text(pinMetaLine(pin, nowMs), style = SupportingText, color = TextMuted)
            }

            if (!pin.permanent) {
                FlowRow(
                    Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(Sm),
                    verticalArrangement = Arrangement.spacedBy(Sm),
                ) {
                    VoteButton("Still active · ${pin.confirmCount}", pin.myVote == 1, pin.canVote) {
                        if (pin.myVote != 1) onVote(1)
                    }
                    VoteButton("Cleared · ${pin.clearCount}", pin.myVote == -1, pin.canVote) {
                        if (pin.myVote != -1) onVote(-1)
                    }
                }
                if (pin.isOwn) {
                    Text("You can't vote on your own pin", style = SupportingText, color = TextMuted)
                }
            }

            if (pin.hasLinkedChannel) {
                if (pin.linkedCommunityJoined) {
                    val name = pin.linkedChannelName?.takeIf { it.isNotBlank() } ?: "channel"
                    OledPrimaryButton("Open #$name", onOpenChannel, Modifier.fillMaxWidth())
                } else {
                    OledSecondaryButton("Discover community", onDiscoverCommunity, Modifier.fillMaxWidth())
                }
            }

            FlowRow(
                Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(Sm),
                verticalArrangement = Arrangement.spacedBy(Sm),
            ) {
                if (pin.isFailed && pin.isOwn) {
                    OledSecondaryButton("Retry", onRetry, leading = { SheetIcon(JsrIcons.ErrorRetry, TextPrimary) })
                }
                if (pin.isOwn) {
                    OledSecondaryButton(
                        "Delete pin",
                        onDelete,
                        leading = { SheetIcon(JsrIcons.Close, DangerCoral) },
                    )
                } else {
                    OledSecondaryButton(
                        "Report",
                        onReport,
                        enabled = pin.serverId != null,
                        leading = { SheetIcon(JsrIcons.ShieldFlag, TextSecondary) },
                    )
                }
            }
        }
    }
}

@Composable
private fun SheetIcon(icon: ImageVector, tint: Color) {
    Icon(icon, contentDescription = null, modifier = Modifier.size(18.dp), tint = tint)
}

@Composable
internal fun CategoryPill(category: RadarCategory, modifier: Modifier = Modifier) {
    Row(
        modifier.background(category.tint, PillShape).padding(horizontal = Sm, vertical = Xs),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(Modifier.size(8.dp).background(category.accent, CircleShape))
        Text(category.label, style = BadgeLabel, color = category.accent, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

@Composable
private fun StatusLabel(text: String, color: Color) {
    Text(text, style = BadgeLabel, color = color, maxLines = 1, overflow = TextOverflow.Ellipsis)
}

/** Outlined toggle; the selected vote fills SurfaceHover with an amber outline. */
@Composable
private fun VoteButton(label: String, selected: Boolean, enabled: Boolean, onClick: () -> Unit) {
    Box(
        Modifier
            .heightIn(min = MinTouchTarget)
            .clip(ButtonShape)
            .background(if (selected) SurfaceHover else Color.Transparent)
            .border(1.dp, if (selected) MoltenAmber else HairlineBorder, ButtonShape)
            .selectable(selected = selected, enabled = enabled, role = Role.Button, onClick = onClick)
            .graphicsLayer { alpha = if (enabled) 1f else 0.5f }
            .padding(horizontal = Lg, vertical = Md),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            label,
            style = ButtonLabel,
            color = if (selected) TextPrimary else TextSecondary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
