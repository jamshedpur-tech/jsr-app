package tech.jamshedpur.app.ui.shell

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import tech.jamshedpur.app.ui.theme.BadgeKind
import tech.jamshedpur.app.ui.theme.BadgeLabel
import tech.jamshedpur.app.ui.theme.ChannelHeader
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MessageBody
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledAvatar
import tech.jamshedpur.app.ui.theme.OledIconButton
import tech.jamshedpur.app.ui.theme.OledPillBadge
import tech.jamshedpur.app.ui.theme.PillShape
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SurfaceHover
import tech.jamshedpur.app.ui.theme.SurfaceObsidian
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.Xs

private val ChannelRowShape = RoundedCornerShape(Sm)
private val SelectedBarWidth = 3.dp
private val ChannelIconSize = 20.dp
private val FooterAvatarSize = 36.dp

/** Channel list for the selected community, with a header and the current-user footer. */
@Composable
fun ChannelSidebar(
    community: CommunityUi?,
    channels: List<ChannelUi>,
    selectedChannelId: Long?,
    currentUserDisplayName: String,
    currentUserHandle: String,
    currentUserInitials: String,
    connectionStatus: ConnectionStatus,
    connectionLabel: String,
    onSelectChannel: (Long) -> Unit,
    onShareInvite: () -> Unit,
    onOpenSettings: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val (textChannels, announcements) = remember(channels) {
        channels.partition { !it.isAnnouncement }
    }
    Column(
        modifier
            .fillMaxHeight()
            .background(SurfaceObsidian),
    ) {
        if (community != null) {
            CommunityHeader(community = community, onShareInvite = onShareInvite)
        }
        Box(
            Modifier
                .fillMaxWidth()
                .height(1.dp)
                .background(HairlineBorder),
        )
        Box(Modifier.weight(1f).fillMaxWidth()) {
            when {
                community == null -> EmptyNotice("Pick a community from the rail to see its channels.")
                channels.isEmpty() -> EmptyNotice("No channels here yet.")
                else -> LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(bottom = Sm),
                ) {
                    channelSection("CHANNELS", "section-channels", textChannels, selectedChannelId, onSelectChannel)
                    channelSection(
                        "ANNOUNCEMENTS",
                        "section-announcements",
                        announcements,
                        selectedChannelId,
                        onSelectChannel,
                    )
                }
            }
        }
        UserFooter(
            displayName = currentUserDisplayName,
            handle = currentUserHandle,
            initials = currentUserInitials,
            status = connectionStatus,
            label = connectionLabel,
            onOpenSettings = onOpenSettings,
        )
    }
}

private fun LazyListScope.channelSection(
    title: String,
    headerKey: String,
    channels: List<ChannelUi>,
    selectedChannelId: Long?,
    onSelectChannel: (Long) -> Unit,
) {
    if (channels.isEmpty()) return
    item(key = headerKey, contentType = "section-header") {
        Text(
            text = title,
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = Lg, end = Lg, top = Lg, bottom = Xs)
                .semantics { heading() },
            style = BadgeLabel.copy(letterSpacing = 0.08.em),
            color = TextSecondary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
    items(
        items = channels,
        key = { it.id },
        contentType = { "channel" },
    ) { channel ->
        ChannelRow(
            channel = channel,
            isSelected = channel.id == selectedChannelId,
            onClick = { onSelectChannel(channel.id) },
        )
    }
}

@Composable
private fun CommunityHeader(
    community: CommunityUi,
    onShareInvite: () -> Unit,
) {
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = 64.dp)
            .padding(start = Lg, end = Xs, top = Sm, bottom = Sm),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Xs),
    ) {
        Column(
            modifier = Modifier.weight(1f).semantics(mergeDescendants = true) { heading() },
            verticalArrangement = Arrangement.spacedBy(Xs),
        ) {
            Text(
                text = community.name,
                style = ChannelHeader,
                color = TextPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            MemberCountPill(community.memberCount)
        }
        OledIconButton(
            icon = JsrIcons.ShareInvite,
            contentDescription = "Share invite to ${community.name}",
            onClick = onShareInvite,
            tint = TextSecondary,
        )
    }
}

@Composable
private fun MemberCountPill(memberCount: Int) {
    val label = if (memberCount == 1) "1 member" else "${formatCompactCount(memberCount)} members"
    Row(
        Modifier
            .background(SurfaceHover, PillShape)
            .padding(horizontal = Sm, vertical = 2.dp),
        horizontalArrangement = Arrangement.spacedBy(Xs),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(
            imageVector = JsrIcons.Users,
            contentDescription = null,
            modifier = Modifier.size(14.dp),
            tint = TextSecondary,
        )
        Text(
            text = label,
            modifier = Modifier.weight(1f, fill = false),
            style = BadgeLabel,
            color = TextSecondary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun ChannelRow(
    channel: ChannelUi,
    isSelected: Boolean,
    onClick: () -> Unit,
) {
    val emphasized = isSelected || channel.hasUnread
    val textColor = if (emphasized) TextPrimary else TextSecondary
    val description = buildString {
        append(if (channel.isAnnouncement) "Announcement channel " else "Channel #")
        append(channel.name)
        if (channel.mentionCount > 0) append(", ${channel.mentionCount} mentions")
        else if (channel.unreadCount > 0) append(", unread messages")
        if (channel.slowmodeSec > 0) append(", slowmode ${formatSlowmode(channel.slowmodeSec)}")
    }
    Row(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = Sm, vertical = 1.dp)
            .heightIn(min = MinTouchTarget)
            .clip(ChannelRowShape)
            .background(if (isSelected) SurfaceHover else Color.Transparent)
            .drawBehind {
                if (isSelected) {
                    val w = SelectedBarWidth.toPx()
                    drawRoundRect(
                        color = MoltenAmber,
                        topLeft = Offset(0f, size.height * 0.2f),
                        size = Size(w, size.height * 0.6f),
                        cornerRadius = CornerRadius(w / 2f),
                    )
                }
            }
            .clickable(onClickLabel = "Open channel", role = Role.Tab, onClick = onClick)
            .semantics {
                contentDescription = description
                selected = isSelected
            }
            .padding(start = Md, end = Sm, top = Xs, bottom = Xs),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(Sm),
    ) {
        Icon(
            imageVector = if (channel.isAnnouncement) JsrIcons.Megaphone else JsrIcons.Hash,
            contentDescription = null,
            modifier = Modifier.size(ChannelIconSize),
            tint = textColor,
        )
        Text(
            text = channel.name,
            modifier = Modifier.weight(1f).clearAndSetSemantics {},
            style = MessageAuthor,
            fontWeight = if (emphasized) FontWeight.SemiBold else FontWeight.Medium,
            color = textColor,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        if (channel.slowmodeSec > 0) {
            OledPillBadge(
                label = formatSlowmode(channel.slowmodeSec),
                kind = BadgeKind.Slowmode,
                modifier = Modifier.clearAndSetSemantics {},
            )
        }
        if (channel.mentionCount > 0) {
            MentionBadge(
                count = channel.mentionCount,
                modifier = Modifier.clearAndSetSemantics {},
            )
        }
    }
}

@Composable
private fun UserFooter(
    displayName: String,
    handle: String,
    initials: String,
    status: ConnectionStatus,
    label: String,
    onOpenSettings: () -> Unit,
) {
    val handleText = "@" + handle.removePrefix("@")
    Column(
        Modifier
            .fillMaxWidth()
            .background(SurfaceSlate)
            .drawBehind {
                drawLine(
                    color = HairlineBorder,
                    start = Offset(0f, 0f),
                    end = Offset(size.width, 0f),
                    strokeWidth = 1.dp.toPx(),
                )
            }
            .padding(start = Md, end = Xs, top = Sm, bottom = Xs),
    ) {
        Row(
            Modifier
                .fillMaxWidth()
                .padding(end = Sm)
                .semantics(mergeDescendants = true) {},
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Sm),
        ) {
            ConnectionDot(status)
            Text(
                text = label.ifBlank { defaultConnectionLabel(status) },
                modifier = Modifier.weight(1f),
                style = BadgeLabel,
                color = connectionColor(status),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Row(
            Modifier
                .fillMaxWidth()
                .heightIn(min = MinTouchTarget),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Sm),
        ) {
            OledAvatar(initials = initials, size = FooterAvatarSize)
            Column(
                Modifier
                    .weight(1f)
                    .semantics(mergeDescendants = true) {},
            ) {
                Text(
                    text = displayName.ifBlank { handleText },
                    style = MessageAuthor,
                    color = TextPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = handleText,
                    style = BadgeLabel,
                    fontWeight = FontWeight.Normal,
                    color = TextSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            OledIconButton(
                icon = JsrIcons.Settings,
                contentDescription = "User settings",
                onClick = onOpenSettings,
                tint = TextSecondary,
            )
        }
    }
}

@Composable
private fun EmptyNotice(text: String) {
    Text(
        text = text,
        modifier = Modifier.fillMaxWidth().padding(Lg),
        style = MessageBody,
        color = TextSecondary,
        textAlign = TextAlign.Center,
    )
}
