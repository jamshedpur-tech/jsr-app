package tech.jamshedpur.app.ui.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.unit.dp
import tech.jamshedpur.app.ui.theme.*

private const val MaxLength = 4000

private fun limitComposerText(text: String): String {
    if (text.length <= MaxLength) return text
    // Keep the counter's UTF-16 limit without splitting a supplementary character.
    val end = if (text[MaxLength - 1].isHighSurrogate()) MaxLength - 1 else MaxLength
    return text.take(end)
}

@Composable
fun MessageComposer(state: ChatUiState, actions: ChatActions, modifier: Modifier = Modifier) {
    Column(
        modifier.fillMaxWidth().navigationBarsPadding().imePadding().padding(Sm),
        verticalArrangement = Arrangement.spacedBy(Xs),
    ) {
        if (!state.canSend) {
            ChatLabel(
                if (state.isAnnouncement) "Announcements • Read only" else "This channel is read only",
                Modifier.align(Alignment.CenterHorizontally).background(SurfaceSlate, PillShape)
                    .padding(horizontal = Lg, vertical = Md),
            )
            return@Column
        }
        state.replyingTo?.let { target ->
            Row(verticalAlignment = Alignment.CenterVertically) {
                ReplySnippet(
                    "Replying to ${target.authorDisplayName}",
                    if (target.isDeleted) "Message deleted" else target.body,
                    Modifier.weight(1f),
                )
                OledIconButton(JsrIcons.Close, "Cancel reply", actions.onCancelReply)
            }
        }
        val text = state.composerText
        val length = text.length
        val attachments = state.pendingAttachmentCount
        val slowmode = state.slowmodeRemainingSec
        if (slowmode > 0 || length > 3500 || attachments > 0) {
            FlowRow(horizontalArrangement = Arrangement.spacedBy(Sm), verticalArrangement = Arrangement.spacedBy(Xs)) {
                if (slowmode > 0) OledPillBadge("Slowmode ${slowmode}s", BadgeKind.Slowmode)
                if (attachments > 0) ComposerBadge("Attachments · $attachments", ElectricCyan)
                if (length > 3500) {
                    val count = "${length / 1000},${(length % 1000).toString().padStart(3, '0')}"
                    ComposerBadge("$count / 4,000", if (length >= MaxLength) DangerCoral else TextSecondary)
                }
            }
        }
        Row(
            Modifier.fillMaxWidth().background(SurfaceSlate, BubbleShape).padding(Xs),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            OledIconButton(JsrIcons.Attach, "Attach image", actions.onAttach, tint = TextSecondary)
            BasicTextField(
                value = text,
                onValueChange = { actions.onTextChange(limitComposerText(it)) },
                modifier = Modifier.weight(1f).heightIn(min = MinTouchTarget).padding(horizontal = Sm),
                textStyle = MessageBody.copy(color = TextPrimary),
                cursorBrush = SolidColor(MoltenAmber),
                maxLines = 5,
                decorationBox = { input ->
                    Box(contentAlignment = Alignment.CenterStart) {
                        if (text.isEmpty()) ChatLabel("Message #${state.channelName}", color = TextMuted, style = MessageBody)
                        input()
                    }
                },
            )
            val enabled = slowmode <= 0 && length <= MaxLength && (attachments > 0 || text.isNotBlank())
            IconButton(onClick = actions.onSend, enabled = enabled, modifier = Modifier.size(MinTouchTarget)) {
                Icon(
                    JsrIcons.ArrowUp, "Send message",
                    Modifier.size(40.dp).background(if (enabled) MoltenAmber else SurfaceHover, PillShape).padding(Sm),
                    tint = if (enabled) CanvasBlack else TextMuted,
                )
            }
        }
    }
}

@Composable
private fun ComposerBadge(label: String, color: Color) {
    ChatLabel(label, Modifier.background(SurfaceHover, PillShape).padding(horizontal = Sm, vertical = Xs), color)
}
