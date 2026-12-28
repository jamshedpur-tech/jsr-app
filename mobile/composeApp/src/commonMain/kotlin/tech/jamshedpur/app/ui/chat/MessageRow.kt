package tech.jamshedpur.app.ui.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.layout.*
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import kotlin.math.roundToInt
import tech.jamshedpur.app.ui.theme.*

@Composable
fun MessageRow(
    message: ChatMessageUi,
    isGroupedWithPrevious: Boolean,
    actions: ChatActions,
    modifier: Modifier = Modifier,
    canReply: Boolean = true,
    attachmentSlot: @Composable (List<ChatAttachmentUi>) -> Unit = { AttachmentSummary(it) },
) {
    var showActions by remember(message.localKey) { mutableStateOf(false) }
    var drag by remember(message.localKey) { mutableFloatStateOf(0f) }
    val currentReply by rememberUpdatedState { actions.onReply(message) }
    val gestures = if (message.isDeleted) Modifier else Modifier
        .pointerInput(message.localKey, canReply) {
            if (!canReply) return@pointerInput
            val threshold = 60.dp.toPx()
            try {
                detectHorizontalDragGestures(
                    onDragEnd = {
                        if (drag >= threshold) currentReply()
                        drag = 0f
                    },
                    onDragCancel = { drag = 0f },
                ) { change, delta ->
                    change.consume()
                    drag = (drag + delta).coerceIn(0f, threshold * 1.4f)
                }
            } finally {
                drag = 0f
            }
        }
        .combinedClickable(
            onClickLabel = "Message actions",
            onLongClick = { showActions = true },
            onClick = { showActions = true },
        )

    Box(modifier.fillMaxWidth()) {
        val dragging by remember(message.localKey) { derivedStateOf { drag > 0f } }
        if (dragging) {
            Icon(JsrIcons.Reply, null, Modifier.padding(Md), tint = MoltenAmber)
        }
        Row(
            Modifier.fillMaxWidth().then(gestures).offset { IntOffset(drag.roundToInt(), 0) }
                .heightIn(min = MinTouchTarget)
                .padding(start = Md, end = Md, top = if (isGroupedWithPrevious) Xs else Md, bottom = Xs),
            horizontalArrangement = Arrangement.spacedBy(Md),
            verticalAlignment = if (isGroupedWithPrevious) Alignment.CenterVertically else Alignment.Top,
        ) {
            if (isGroupedWithPrevious) Spacer(Modifier.width(40.dp))
            else OledAvatar(message.authorInitials)
            Column(Modifier.weight(1f)) {
                if (!isGroupedWithPrevious) AuthorHeader(message)
                if (message.isDeleted) {
                    ChatLabel("Message deleted")
                } else {
                    message.replyTo?.let { ReplySnippet(it.authorDisplayName, it.bodyPreview) }
                    MessageContent(message, actions, attachmentSlot)
                }
            }
        }
    }
    if (showActions && !message.isDeleted) {
        MessageActions(message, actions, canReply) { showActions = false }
    }
}

@Composable
private fun AuthorHeader(message: ChatMessageUi) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Sm)) {
        ChatLabel(message.authorDisplayName, Modifier.weight(1f), TextPrimary, MessageAuthor)
        ChatLabel(message.timestampLabel, Modifier.widthIn(max = 112.dp), style = TimestampMono)
    }
    FlowRow(horizontalArrangement = Arrangement.spacedBy(Xs), verticalArrangement = Arrangement.spacedBy(Xs)) {
        ChatLabel("@${message.authorHandle.removePrefix("@")}", Modifier.padding(vertical = Xs))
        val mask = message.verifiedBadgeMask
        if (mask and 1 != 0) OledPillBadge("Local", BadgeKind.Local)
        if (mask and 2 != 0) OledPillBadge("College", BadgeKind.College)
        if (mask and 4 != 0) OledPillBadge("Dev", BadgeKind.Dev)
    }
}

@Composable
internal fun ReplySnippet(author: String, preview: String, modifier: Modifier = Modifier) {
    Column(
        modifier.fillMaxWidth().background(SurfaceSlate, BubbleShape).drawBehind {
            drawRect(MoltenAmber, size = Size(3.dp.toPx(), size.height))
        }.padding(horizontal = Md, vertical = Xs),
    ) {
        ChatLabel(author, color = MoltenAmber)
        ChatLabel(preview.ifBlank { "Attachment" })
    }
}

@Composable
internal fun AttachmentSummary(attachments: List<ChatAttachmentUi>) {
    ChatLabel("Attachments · ${attachments.size}", color = ElectricCyan)
}

@Composable
private fun MessageContent(
    message: ChatMessageUi,
    actions: ChatActions,
    attachmentSlot: @Composable (List<ChatAttachmentUi>) -> Unit,
) {
    val pending = message.status == MessageSendStatus.PENDING
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.Bottom) {
        Column(Modifier.weight(1f)) {
            if (message.body.isNotEmpty()) {
                Text(
                    message.body,
                    style = MessageBody,
                    color = if (pending) TextPrimary.copy(alpha = 0.72f) else TextPrimary,
                )
            }
            if (message.attachments.isNotEmpty()) attachmentSlot(message.attachments)
            if (message.isEdited) ChatLabel("(edited)")
        }
        when (message.status) {
            MessageSendStatus.PENDING -> Icon(JsrIcons.ClockPending, "Pending", Modifier.size(Lg), TextSecondary)
            MessageSendStatus.SENT -> Icon(JsrIcons.DoubleCheck, "Sent", Modifier.size(Lg), SuccessEmerald)
            MessageSendStatus.FAILED -> Unit
        }
    }
    if (message.status == MessageSendStatus.FAILED) {
        Box(
            Modifier.clip(PillShape).clickable { actions.onRetry(message) }
                .heightIn(min = MinTouchTarget).padding(vertical = Sm),
            contentAlignment = Alignment.Center,
        ) {
            ChatLabel(
                "Failed • Tap to retry",
                Modifier.background(DangerCoral.copy(alpha = 0.15f), PillShape).padding(Sm),
                DangerCoral,
            )
        }
    }
    if (message.reactions.isNotEmpty()) {
        FlowRow(horizontalArrangement = Arrangement.spacedBy(Xs)) {
            for (chip in message.reactions) {
                Box(
                    Modifier.clip(PillShape).clickable { actions.onReact(message, chip.emoji) }
                        .sizeIn(minWidth = MinTouchTarget, minHeight = MinTouchTarget),
                    contentAlignment = Alignment.Center,
                ) {
                    val outline = if (chip.reactedByMe) Modifier.border(1.dp, MoltenAmber, PillShape) else Modifier
                    ChatLabel(
                        "${chip.emoji}  ${chip.count}",
                        outline.background(SurfaceHover, PillShape).padding(horizontal = Md, vertical = Xs),
                        TextPrimary,
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun MessageActions(
    message: ChatMessageUi,
    actions: ChatActions,
    canReply: Boolean,
    dismiss: () -> Unit,
) {
    ModalBottomSheet(
        onDismissRequest = dismiss,
        containerColor = SurfaceSlate,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceEvenly) {
            for (emoji in listOf("👍", "🔥", "🚀", "❤️")) {
                Box(
                    Modifier.size(MinTouchTarget).clip(PillShape).clickable(onClickLabel = "React $emoji") {
                        dismiss()
                        actions.onReact(message, emoji)
                    },
                    contentAlignment = Alignment.Center,
                ) { ChatLabel(emoji, style = ChannelHeader) }
            }
        }
        if (canReply) DropdownMenuItem(
            text = { ChatLabel("Reply", color = TextPrimary, style = MessageAuthor) },
            onClick = { dismiss(); actions.onReply(message) },
        )
        if (message.body.isNotEmpty()) DropdownMenuItem(
            text = { ChatLabel("Copy", color = TextPrimary, style = MessageAuthor) },
            onClick = { dismiss(); actions.onCopy(message.body) },
        )
        DropdownMenuItem(
            text = { ChatLabel("Report", color = DangerCoral, style = MessageAuthor) },
            onClick = { dismiss(); actions.onReport(message) },
        )
        if (message.isOwnMessage) DropdownMenuItem(
            text = { ChatLabel("Delete", color = DangerCoral, style = MessageAuthor) },
            onClick = { dismiss(); actions.onDelete(message) },
        )
    }
}
