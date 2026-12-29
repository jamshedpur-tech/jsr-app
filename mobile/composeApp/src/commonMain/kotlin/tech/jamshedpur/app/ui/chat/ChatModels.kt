package tech.jamshedpur.app.ui.chat

enum class MessageSendStatus { PENDING, SENT, FAILED }

data class ReactionChipUi(val emoji: String, val count: Int, val reactedByMe: Boolean)

data class ReplySnippetUi(val messageId: Long, val authorDisplayName: String, val bodyPreview: String)

data class ChatAttachmentUi(
    val objectKey: String,
    val url: String,
    val width: Int,
    val height: Int,
    val sizeBytes: Long,
)

data class ChatMessageUi(
    val localKey: String,
    val serverId: Long?,
    val clientNonce: String,
    val authorId: Long,
    val authorHandle: String,
    val authorDisplayName: String,
    val authorInitials: String,
    val verifiedBadgeMask: Int,
    val body: String,
    val timestampLabel: String,
    val dateGroupLabel: String,
    val replyTo: ReplySnippetUi?,
    val attachments: List<ChatAttachmentUi>,
    val reactions: List<ReactionChipUi>,
    val status: MessageSendStatus,
    val isOwnMessage: Boolean,
    val isEdited: Boolean,
    val isDeleted: Boolean,
)

sealed interface ChatTimelineItem {
    val stableKey: String
    val contentType: String

    data class DateDivider(val id: String, val label: String) : ChatTimelineItem {
        override val stableKey = "date:$id"
        override val contentType = "date"
    }

    data class MessageItem(val message: ChatMessageUi, val isGroupedWithPrevious: Boolean) : ChatTimelineItem {
        override val stableKey = "message:${message.localKey}"
        override val contentType = if (isGroupedWithPrevious) "grouped" else "message"
    }
}

/** Build once per history update. Supply real times, including local send times for queued messages. */
fun buildChatTimeline(
    newestFirst: List<ChatMessageUi>,
    epochMillis: (ChatMessageUi) -> Long,
): List<ChatTimelineItem> = buildList {
    newestFirst.forEachIndexed { index, message ->
        val previous = newestFirst.getOrNull(index + 1)
        val sameDay = previous != null && previous.dateGroupLabel == message.dateGroupLabel
        val grouped = sameDay && previous.authorId == message.authorId &&
            !previous.isDeleted && !message.isDeleted &&
            epochMillis(message) - epochMillis(previous) in 0L..300_000L
        add(ChatTimelineItem.MessageItem(message, grouped))
        if (!sameDay) add(ChatTimelineItem.DateDivider(id = message.localKey, label = message.dateGroupLabel))
    }
}

/** Items are newest first. Keep localKey unchanged when a server acknowledgement arrives. */
data class ChatUiState(
    val channelName: String,
    val channelTopic: String?,
    val isAnnouncement: Boolean,
    val canSend: Boolean,
    val slowmodeRemainingSec: Int,
    val connectionBanner: String?,
    val items: List<ChatTimelineItem>,
    val typingUsers: List<String>,
    val unreadJumpCount: Int,
    val replyingTo: ChatMessageUi?,
    val composerText: String,
    val pendingAttachmentCount: Int,
    val isLoadingHistory: Boolean,
)

class ChatActions(
    val onMenu: () -> Unit,
    val onMembers: () -> Unit,
    val onReply: (ChatMessageUi) -> Unit,
    val onCancelReply: () -> Unit,
    val onReact: (ChatMessageUi, String) -> Unit,
    val onCopy: (String) -> Unit,
    val onReport: (ChatMessageUi) -> Unit,
    val onDelete: (ChatMessageUi) -> Unit,
    val onRetry: (ChatMessageUi) -> Unit,
    val onAttach: () -> Unit,
    val onTextChange: (String) -> Unit,
    val onSend: () -> Unit,
    val onRadar: (() -> Unit)? = null,
)
