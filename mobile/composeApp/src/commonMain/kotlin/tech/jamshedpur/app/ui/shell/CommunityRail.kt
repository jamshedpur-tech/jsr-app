package tech.jamshedpur.app.ui.shell

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.core.spring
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
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.coerceAtLeast
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledAvatar
import tech.jamshedpur.app.ui.theme.RailIconRadius
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SuccessEmerald
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.Xl
import tech.jamshedpur.app.ui.theme.Xs

/** Fixed rail width; [MainShellScreen] sizes the channel sidebar from what remains. */
val RailWidth = 68.dp

private val RailItemSize = MinTouchTarget
private val PillWidth = 4.dp
private val PillActiveHeight = 40.dp
private val PillUnreadHeight = 8.dp
private val InactiveCorner = 24.dp
private val RailSeparatorWidth = 32.dp

private val pillSpring = spring<Dp>(
    dampingRatio = Spring.DampingRatioMediumBouncy,
    stiffness = Spring.StiffnessMediumLow,
)
private val cornerSpring = spring<Dp>(
    dampingRatio = Spring.DampingRatioLowBouncy,
    stiffness = Spring.StiffnessMedium,
)

/**
 * Discord-style community rail: scrollable community icons with pinned Discover,
 * Add/Join and Profile actions at the bottom.
 */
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
                    isSelected = community.id == selectedCommunityId,
                    onClick = { onSelectCommunity(community.id) },
                )
            }
        }

        Box(
            Modifier
                .padding(vertical = Xs)
                .width(RailSeparatorWidth)
                .height(1.dp)
                .background(HairlineBorder),
        )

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
            Box(
                Modifier
                    .size(RailItemSize)
                    .clip(CircleShape)
                    .clickable(
                        onClickLabel = "Open profile and settings",
                        role = Role.Button,
                        onClick = onOpenProfile,
                    ),
                contentAlignment = Alignment.Center,
            ) {
                OledAvatar(
                    initials = currentUserInitials,
                    online = isOnline,
                    size = RailItemSize,
                    description = if (isOnline) "Your profile, online" else "Your profile, offline",
                )
            }
        }
    }
}

@Composable
private fun RailCommunityItem(
    community: CommunityUi,
    isSelected: Boolean,
    onClick: () -> Unit,
) {
    val pillHeight = animateDpAsState(
        targetValue = when {
            isSelected -> PillActiveHeight
            community.hasUnread -> PillUnreadHeight
            else -> 0.dp
        },
        animationSpec = pillSpring,
        label = "RailPillHeight",
    )
    val pillColor = animateColorAsState(
        targetValue = if (isSelected) MoltenAmber else TextPrimary,
        label = "RailPillColor",
    )
    val corner = animateDpAsState(
        targetValue = if (isSelected) RailIconRadius else InactiveCorner,
        animationSpec = cornerSpring,
        label = "RailIconCorner",
    )
    val container = animateColorAsState(
        targetValue = if (isSelected) MoltenAmber else SurfaceSlate,
        label = "RailIconContainer",
    )
    val description = buildString {
        append(community.name)
        when {
            community.mentionCount > 0 -> append(", ${community.mentionCount} mentions")
            community.unreadCount > 0 -> append(", unread messages")
        }
    }

    // Animated values are read only in draw/layer blocks, so springs never recompose the item.
    Box(
        Modifier
            .fillMaxWidth()
            .drawBehind {
                val h = pillHeight.value.toPx().coerceAtLeast(0f)
                if (h > 0f) {
                    // Start the shape off-edge so only its rounded right half shows.
                    val w = PillWidth.toPx()
                    clipRect(left = 0f, top = 0f, right = w, bottom = size.height) {
                        drawRoundRect(
                            color = pillColor.value,
                            topLeft = Offset(-w, (size.height - h) / 2f),
                            size = Size(w * 2f, h),
                            cornerRadius = CornerRadius(minOf(w, h / 2f)),
                        )
                    }
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        Box(Modifier.size(RailItemSize)) {
            Box(
                Modifier
                    .matchParentSize()
                    .graphicsLayer {
                        shape = RoundedCornerShape(corner.value.coerceAtLeast(0.dp))
                        clip = true
                    }
                    .drawBehind { drawRect(container.value) }
                    .clickable(
                        onClickLabel = "Open community",
                        role = Role.Tab,
                        onClick = onClick,
                    )
                    .semantics {
                        contentDescription = description
                        selected = isSelected
                    },
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = community.iconInitials.ifBlank { initialsOf(community.name) }.takeCodePoints(3),
                    modifier = Modifier.padding(horizontal = Xs).clearAndSetSemantics {},
                    color = if (isSelected) CanvasBlack else TextPrimary,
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
            .clip(CircleShape)
            .background(SurfaceSlate)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics { contentDescription = description },
        contentAlignment = Alignment.Center,
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            modifier = Modifier.size(Xl),
            tint = SuccessEmerald,
        )
    }
}
