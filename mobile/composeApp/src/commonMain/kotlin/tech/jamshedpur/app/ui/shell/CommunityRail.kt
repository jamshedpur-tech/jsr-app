package tech.jamshedpur.app.ui.shell

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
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
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.MoltenAmberGlow
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SurfaceHover
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.Xl
import tech.jamshedpur.app.ui.theme.Xs

/** Fixed rail width; [MainShellScreen] sizes the channel sidebar from what remains. */
val RailWidth = 68.dp

private val RailItemSize = MinTouchTarget
private val TileShape = RoundedCornerShape(12.dp)
private val TileSize = 44.dp
private val RailSeparatorWidth = 32.dp

/** Profile access lives in the sidebar footer. Keep the rail API compatible with MainShellScreen. */
@Composable
fun CommunityRail(
    communities: List<CommunityUi>,
    selectedCommunityId: Long?,
    currentUserInitials: String,
    isOnline: Boolean,
    onSelectCommunity: (Long) -> Unit,
    onDiscover: () -> Unit,
    onAddCommunity: () -> Unit,
    onOpenProfile: () -> Unit,
    modifier: Modifier = Modifier,
    isRadarActive: Boolean = false,
    onOpenRadar: (() -> Unit)? = null,
) {
    Column(
        modifier
            .width(RailWidth)
            .fillMaxHeight()
            .background(CanvasBlack)
            .drawBehind {
                val stroke = 1.dp.toPx()
                val x = size.width - stroke / 2f
                drawLine(HairlineBorder, Offset(x, 0f), Offset(x, size.height), strokeWidth = stroke)
            },
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        if (onOpenRadar != null) {
            // Pinned outside the list so it never scrolls away.
            RailRadarItem(isSelected = isRadarActive, onClick = onOpenRadar)
            RailSeparator()
        }
        LazyColumn(
            modifier = Modifier.weight(1f).fillMaxWidth(),
            contentPadding = PaddingValues(vertical = Sm),
            verticalArrangement = Arrangement.spacedBy(Sm),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            items(
                items = communities,
                key = { it.id },
                contentType = { "community" },
            ) { community ->
                RailCommunityItem(
                    community = community,
                    isSelected = community.id == selectedCommunityId && !isRadarActive,
                    onClick = { onSelectCommunity(community.id) },
                )
            }
        }

        RailSeparator()

        Column(
            modifier = Modifier.padding(vertical = Sm),
            verticalArrangement = Arrangement.spacedBy(Sm),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            RailActionButton(
                icon = JsrIcons.Compass,
                description = "Discover communities",
                onClick = onDiscover,
            )
            RailActionButton(
                icon = JsrIcons.Plus,
                description = "Create or join a community",
                onClick = onAddCommunity,
            )
        }
    }
}

@Composable
private fun RailSeparator() {
    Box(
        Modifier
            .padding(vertical = Xs)
            .width(RailSeparatorWidth)
            .height(1.dp)
            .background(HairlineBorder),
    )
}

/** Jamshedpur Radar entry, a tab like the communities below it, with an amber active indicator. */
@Composable
private fun RailRadarItem(isSelected: Boolean, onClick: () -> Unit) {
    Box(Modifier.fillMaxWidth().padding(top = Sm, bottom = Xs), contentAlignment = Alignment.Center) {
        if (isSelected) {
            Box(
                Modifier.align(Alignment.CenterStart)
                    .width(3.dp).height(32.dp)
                    .background(MoltenAmber, CircleShape),
            )
        }
        Box(
            Modifier.size(RailItemSize)
                .clip(TileShape)
                .clickable(onClickLabel = "Open Jamshedpur Radar", role = Role.Tab, onClick = onClick)
                .semantics {
                    contentDescription = "Jamshedpur Radar"
                    selected = isSelected
                }
                .padding((RailItemSize - TileSize) / 2)
                .background(if (isSelected) MoltenAmberGlow else SurfaceHover, TileShape),
            contentAlignment = Alignment.Center,
        ) {
            Icon(
                imageVector = JsrIcons.Radar,
                contentDescription = null,
                modifier = Modifier.size(Xl),
                tint = if (isSelected) MoltenAmber else TextPrimary,
            )
        }
    }
}

@Composable
private fun RailCommunityItem(
    community: CommunityUi,
    isSelected: Boolean,
    onClick: () -> Unit,
) {
    val description = buildString {
        append(community.name)
        when {
            community.mentionCount > 0 -> append(", ${community.mentionCount} mentions")
            community.unreadCount > 0 -> append(", unread messages")
        }
    }

    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
        if (isSelected || community.hasUnread) {
            Box(
                Modifier.align(Alignment.CenterStart)
                    .width(3.dp).height(if (isSelected) 32.dp else 8.dp)
                    .background(TextPrimary, CircleShape),
            )
        }
        Box(Modifier.size(RailItemSize), contentAlignment = Alignment.Center) {
            Box(
                Modifier.size(RailItemSize)
                    .clip(TileShape)
                    .clickable(onClickLabel = "Open community", role = Role.Tab, onClick = onClick)
                    .semantics {
                        contentDescription = description
                        selected = isSelected
                    }
                    .padding((RailItemSize - TileSize) / 2)
                    .background(SurfaceHover, TileShape),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = community.iconInitials.ifBlank { initialsOf(community.name) }.takeCodePoints(3),
                    modifier = Modifier.padding(horizontal = Xs).clearAndSetSemantics {},
                    color = TextPrimary,
                    style = MessageAuthor,
                    autoSize = TextAutoSize.StepBased(minFontSize = 8.sp, maxFontSize = 16.sp),
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            if (community.mentionCount > 0) {
                MentionBadge(
                    count = community.mentionCount,
                    modifier = Modifier
                        .align(Alignment.BottomEnd)
                        .offset(x = Xs, y = Xs)
                        .clearAndSetSemantics {},
                    outline = CanvasBlack,
                )
            }
        }
    }
}

@Composable
private fun RailActionButton(
    icon: ImageVector,
    description: String,
    onClick: () -> Unit,
) {
    Box(
        Modifier
            .size(RailItemSize)
            .clip(TileShape)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics { contentDescription = description }
            .padding((RailItemSize - TileSize) / 2)
            .background(SurfaceHover, TileShape),
        contentAlignment = Alignment.Center,
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            modifier = Modifier.size(Xl),
            tint = TextPrimary,
        )
    }
}
