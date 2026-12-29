package tech.jamshedpur.app.ui.chat

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.spring
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.awaitHorizontalTouchSlopOrCancellation
import androidx.compose.foundation.gestures.horizontalDrag
import androidx.compose.foundation.layout.*
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.*
import androidx.compose.ui.AbsoluteAlignment
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlin.math.roundToInt
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.launch
import tech.jamshedpur.app.ui.theme.*

private val AvatarSize = 36.dp
private val ReplyThreshold = 60.dp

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
    val drag = remember(message.localKey) { Animatable(0f) }
    val scope = rememberCoroutineScope()
    val haptics = LocalHapticFeedback.current
    val currentReply by rememberUpdatedState { actions.onReply(message) }
    val gestures = if (message.isDeleted) Modifier else Modifier
        .pointerInput(message.localKey, canReply, haptics) {
            if (!canReply) return@pointerInput
            val threshold = ReplyThreshold.toPx()
            awaitEachGesture {
                val down = awaitFirstDown(requireUnconsumed = false)
                var offset = 0f
                var ticked = false
                fun moveBy(delta: Float) {
                    offset = (offset + delta).coerceIn(0f, threshold * 1.4f)
                    if (!ticked && offset >= threshold) {
                        ticked = true
                        haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                    }
                    scope.launch(start = CoroutineStart.UNDISPATCHED) { drag.snapTo(offset) }
                }

                // Claim only rightward slop. Leave a left swipe to the parent.
                var leftward = false
                val start = awaitHorizontalTouchSlopOrCancellation(down.id) { change, over ->
                    if (over < 0f) leftward = true
                    if (!leftward && over > 0f) {
                        change.consume()
                        offset = drag.value
                        moveBy(over)
                    }
                } ?: return@awaitEachGesture
                try {
                    val released = horizontalDrag(start.id) { change ->
                        val delta = change.positionChange().x
                        if (delta > 0f || offset > 0f) {
                            change.consume()
                            moveBy(delta)
                        }
                    }
                    if (released && offset >= threshold) currentReply()
                } finally {
                    scope.launch { drag.animateTo(0f, spring()) }
                }
            }
        }
        .semantics {
            if (message.isOwnMessage && message.status == MessageSendStatus.SENT) {
                contentDescription = "Sent"
            }
            customActions = buildList {
                if (canReply) add(CustomAccessibilityAction("Reply") {
                    actions.onReply(message)
                    true
                })
                if (message.body.isNotEmpty()) add(CustomAccessibilityAction("Copy") {
                    actions.onCopy(message.body)
                    true
                })
            }
        }
        .combinedClickable(
            onClickLabel = "Message actions",
            onLongClick = { showActions = true },
            onClick = { showActions = true },
        )

    Box(modifier.fillMaxWidth()) {
        val dragging by remember(message.localKey) { derivedStateOf { drag.value > 0f } }
        if (dragging) {
            Icon(
                JsrIcons.Reply, null,
                Modifier.align(AbsoluteAlignment.TopLeft).size(24.dp).graphicsLayer {
                    val progress = (drag.value / ReplyThreshold.toPx()).coerceIn(0f, 1f)
                    translationX = (drag.value - size.width) / 2f
                    translationY = Md.toPx()
                    alpha = progress
                    scaleX = progress
                    scaleY = progress
                },
                tint = MoltenAmber,
            )
        }
        val spacing = if (isGroupedWithPrevious) Modifier.padding(vertical = 2.dp)
        else Modifier.heightIn(min = MinTouchTarget).padding(top = Md, bottom = Xs)
        Row(
            Modifier.fillMaxWidth().then(gestures).absoluteOffset { IntOffset(drag.value.roundToInt(), 0) }
                .then(spacing).padding(horizontal = Md),
            horizontalArrangement = Arrangement.spacedBy(Md),
        ) {
            if (isGroupedWithPrevious) Spacer(Modifier.width(AvatarSize))
            else OledAvatar(message.authorInitials, size = AvatarSize, seedKey = message.authorId.toString())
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
        ChatLabel(message.authorDisplayName, Modifier.weight(1f, fill = false), TextPrimary, MessageAuthor)
        if (message.verifiedBadgeMask != 0) {
            Icon(JsrIcons.VerifiedBadge, "Verified", Modifier.size(14.dp), tint = TextSecondary)
        }
        ChatLabel(message.timestampLabel, Modifier.widthIn(max = 112.dp), TextMuted, TimestampMono)
    }
}

@Composable
internal fun ReplySnippet(author: String, preview: String, modifier: Modifier = Modifier) {
    Row(
        modifier.fillMaxWidth().drawBehind {
            drawRect(HairlineBorder, size = Size(2.dp.toPx(), size.height))
        }.padding(start = Sm),
    ) {
        ChatLabel(author, Modifier.widthIn(max = 160.dp), style = TimestampMono)
        ChatLabel(" · ${preview.ifBlank { "Attachment" }}", Modifier.weight(1f), style = TimestampMono)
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
    val status = message.status.takeIf { message.isOwnMessage }
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.Bottom) {
        Column(Modifier.weight(1f)) {
            if (message.body.isNotEmpty() || message.isEdited) {
                if (message.isEdited) {
                    Text(
                        buildAnnotatedString {
                            append(message.body)
                            withStyle(SpanStyle(color = TextMuted, fontSize = 12.sp)) { append(" (edited)") }
                        },
                        style = MessageBody, color = TextPrimary,
                    )
                } else {
                    Text(message.body, style = MessageBody, color = TextPrimary)
                }
            }
            if (message.attachments.isNotEmpty()) attachmentSlot(message.attachments)
        }
        if (status == MessageSendStatus.PENDING) {
            Icon(JsrIcons.Clock, "Pending", Modifier.size(12.dp), tint = TextMuted)
        }
    }
    if (status == MessageSendStatus.FAILED) {
        Box(
            Modifier.clickable(role = Role.Button) { actions.onRetry(message) }.heightIn(min = MinTouchTarget),
            contentAlignment = Alignment.CenterStart,
        ) {
            ChatLabel("Not sent · Tap to retry", color = DangerCoral)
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
                    val fill = if (chip.reactedByMe) MoltenAmber.copy(alpha = 0.14f) else SurfaceSlate
                    Box(
                        Modifier.background(fill, PillShape).height(28.dp).padding(horizontal = Md),
                        contentAlignment = Alignment.Center,
                    ) {
                        ChatLabel(
                            "${chip.emoji}  ${chip.count}",
                            color = if (chip.reactedByMe) MoltenAmber else TextPrimary,
                        )
                    }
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
