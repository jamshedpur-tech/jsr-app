package tech.jamshedpur.app.ui.chat

import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.launch
import tech.jamshedpur.app.ui.theme.*

@Composable
fun ChatScreen(
    state: ChatUiState,
    actions: ChatActions,
    modifier: Modifier = Modifier,
    listState: LazyListState = rememberLazyListState(),
    attachmentSlot: @Composable (List<ChatAttachmentUi>) -> Unit = { AttachmentSummary(it) },
) {
    Column(modifier.fillMaxSize().background(CanvasBlack)) {
        ChatTopBar(state.channelName, state.channelTopic, actions.onMenu, actions.onMembers, onRadar = actions.onRadar)
        ConnectionStatusBanner(state.connectionBanner)
        Box(Modifier.weight(1f).fillMaxWidth()) {
            if (state.items.isEmpty() && !state.isLoadingHistory) {
                WelcomeCard(state.channelName, state.isAnnouncement, Modifier.align(Alignment.Center))
            } else {
                Timeline(state.items, state.isLoadingHistory, state.canSend, actions, listState, attachmentSlot)
            }
        }
        val scope = rememberCoroutineScope()
        androidx.compose.animation.AnimatedVisibility(
            visible = state.items.isNotEmpty() && listState.canScrollBackward,
            modifier = Modifier.align(Alignment.CenterHorizontally).padding(vertical = Sm),
            enter = fadeIn(),
            exit = fadeOut(),
        ) {
            JumpToBottomPill(state.unreadJumpCount) {
                scope.launch { listState.animateScrollToItem(0) }
            }
        }
        TypingIndicator(state.typingUsers)
        MessageComposer(state, actions)
    }
}

@Composable
private fun Timeline(
    items: List<ChatTimelineItem>,
    loading: Boolean,
    canSend: Boolean,
    actions: ChatActions,
    listState: LazyListState,
    attachmentSlot: @Composable (List<ChatAttachmentUi>) -> Unit,
) {
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        state = listState,
        reverseLayout = true,
        contentPadding = PaddingValues(vertical = Sm),
    ) {
        items(items, key = { it.stableKey }, contentType = { it.contentType }) { item ->
            when (item) {
                is ChatTimelineItem.DateDivider -> Row(
                    Modifier.fillMaxWidth().padding(Md),
                    horizontalArrangement = Arrangement.spacedBy(Md),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Spacer(Modifier.weight(1f).height(1.dp).background(HairlineBorder))
                    ChatLabel(
                        item.label.uppercase(), Modifier.widthIn(max = 220.dp),
                        TextMuted, BadgeLabel.copy(fontSize = 11.sp),
                    )
                    Spacer(Modifier.weight(1f).height(1.dp).background(HairlineBorder))
                }
                is ChatTimelineItem.MessageItem -> MessageRow(
                    item.message, item.isGroupedWithPrevious, actions,
                    canReply = canSend, attachmentSlot = attachmentSlot,
                )
            }
        }
        if (loading) item(key = "loading", contentType = "loading") {
            Box(Modifier.fillMaxWidth().padding(Lg), contentAlignment = Alignment.Center) {
                CircularProgressIndicator(Modifier.size(Xl), color = MoltenAmber)
            }
        }
    }
}

@Composable
private fun JumpToBottomPill(unread: Int, onClick: () -> Unit) {
    Row(
        Modifier.clip(PillShape).background(SurfaceSlate).border(1.dp, HairlineBorder, PillShape)
            .clickable(onClick = onClick)
            .heightIn(min = MinTouchTarget).padding(horizontal = Lg),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        ChatLabel(if (unread > 0) "↓ $unread new" else "Jump to latest", color = TextPrimary, style = MessageAuthor)
    }
}

@Composable
private fun WelcomeCard(channel: String, announcement: Boolean, modifier: Modifier) {
    Column(modifier.padding(Lg).widthIn(max = 480.dp).fillMaxWidth()) {
        Icon(
            if (announcement) JsrIcons.Megaphone else JsrIcons.Hash, null,
            Modifier.size(32.dp), tint = MoltenAmber,
        )
        Spacer(Modifier.height(Md))
        ChatLabel("Welcome to #$channel", color = TextPrimary, style = ChannelHeader)
        Text(
            if (announcement) "Channel announcements will appear here." else "This is the start of the conversation.",
            style = SubtitleText, color = TextSecondary,
        )
    }
}
