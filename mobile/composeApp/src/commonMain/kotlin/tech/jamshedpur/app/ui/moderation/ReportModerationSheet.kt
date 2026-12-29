package tech.jamshedpur.app.ui.moderation

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.SheetValue
import androidx.compose.material3.Text
import androidx.compose.material3.rememberBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import jsr.v1.CreateReportRequest
import jsr.v1.ReportReason
import tech.jamshedpur.app.ui.theme.CardShape
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.OledIconButton
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.PillShape
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SurfaceObsidian
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary

sealed interface ReportTarget {
    val userId: Long
    val preview: String

    data class User(override val userId: Long, override val preview: String) : ReportTarget
    data class Message(
        override val userId: Long,
        override val preview: String,
        val channelId: Long,
        val messageId: Long,
    ) : ReportTarget

    /** A Jamshedpur Radar pin. [pinId] is the server id, sent as `map_pin_id`. */
    data class MapPin(
        override val userId: Long,
        val titlePreview: String,
        val pinId: Long,
    ) : ReportTarget {
        override val preview: String get() = titlePreview
    }
}

private val reasons = listOf(
    "Spam" to ReportReason.REPORT_REASON_SPAM,
    "Harassment" to ReportReason.REPORT_REASON_HARASSMENT,
    "NSFW" to ReportReason.REPORT_REASON_NSFW,
    "Impersonation" to ReportReason.REPORT_REASON_IMPERSONATION,
    "Other" to ReportReason.REPORT_REASON_OTHER,
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ReportModerationSheet(
    target: ReportTarget,
    onDismissRequest: () -> Unit,
    onSubmit: (CreateReportRequest) -> Unit,
    submitting: Boolean = false,
) {
    val message = target as? ReportTarget.Message
    val pin = target as? ReportTarget.MapPin
    var reason by rememberSaveable(target.userId, message?.messageId, pin?.pinId) { mutableStateOf<String?>(null) }
    var notes by rememberSaveable(target.userId, message?.messageId, pin?.pinId) { mutableStateOf("") }
    val title = when (target) {
        is ReportTarget.User -> "Report user"
        is ReportTarget.Message -> "Report message"
        is ReportTarget.MapPin -> "Report pin"
    }
    val selected = reasons.firstOrNull { it.second.name == reason }?.second

    ModalBottomSheet(
        onDismissRequest = onDismissRequest,
        sheetState = rememberBottomSheetState(
            initialValue = SheetValue.Hidden,
            enabledValues = setOf(SheetValue.Hidden, SheetValue.Expanded),
        ),
        containerColor = SurfaceSlate,
        contentColor = TextPrimary,
    ) {
        Column(
            Modifier.fillMaxWidth().imePadding().verticalScroll(rememberScrollState()).padding(Lg),
            verticalArrangement = Arrangement.spacedBy(Md),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(title, Modifier.weight(1f), style = ScreenTitle)
                OledIconButton(JsrIcons.Close, "Close report", onDismissRequest)
            }
            Text(
                target.preview, Modifier.fillMaxWidth().background(SurfaceObsidian, CardShape).padding(Md),
                color = TextSecondary, maxLines = 3, overflow = TextOverflow.Ellipsis,
            )
            Text("Reason", style = MessageAuthor, maxLines = 1, overflow = TextOverflow.Ellipsis)
            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(Sm),
                verticalArrangement = Arrangement.spacedBy(Sm),
            ) {
                reasons.forEach { (label, value) ->
                    FilterChip(
                        selected = selected == value,
                        onClick = { reason = value.name },
                        enabled = !submitting,
                        modifier = Modifier.heightIn(min = MinTouchTarget),
                        shape = PillShape,
                        label = { Text(label, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                    )
                }
            }
            OutlinedTextField(
                value = notes,
                onValueChange = { notes = it },
                modifier = Modifier.fillMaxWidth(),
                label = { Text("Notes (optional)", maxLines = 1, overflow = TextOverflow.Ellipsis) },
                minLines = 2,
                maxLines = 4,
                enabled = !submitting,
            )
            OledPrimaryButton(
                "Submit Report",
                onClick = {
                    if (selected != null) {
                        onSubmit(CreateReportRequest(
                            target_user_id = target.userId,
                            channel_id = message?.channelId ?: 0L,
                            message_id = message?.messageId ?: 0L,
                            reason = selected,
                            notes = notes.trim(),
                            map_pin_id = pin?.pinId ?: 0L,
                        ))
                    }
                },
                modifier = Modifier.fillMaxWidth().heightIn(min = MinTouchTarget),
                enabled = selected != null && !submitting,
            )
        }
    }
}
