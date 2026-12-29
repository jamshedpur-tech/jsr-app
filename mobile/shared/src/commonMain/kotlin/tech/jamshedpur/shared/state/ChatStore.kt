package tech.jamshedpur.shared.state

import jsr.v1.Attachment
import jsr.v1.CreateReportRequest
import jsr.v1.ReportReason
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import tech.jamshedpur.shared.db.*
import tech.jamshedpur.shared.repository.JsrRepository
import tech.jamshedpur.shared.ws.*

data class ChatStoreState(
    val channelId: Long? = null,
    val messages: List<Message> = emptyList(),
    val typingUsers: Set<Long> = emptySet(),
    val connectionState: WsConnectionState = WsConnectionState.DISCONNECTED,
    val replyingToMessageId: Long? = null,
    val composerText: String = "",
    val pendingUploads: List<Pending_upload> = emptyList(),
    val slowmodeRemainingSec: Int = 0,
    val isSending: Boolean = false,
    val loadingHistory: Boolean = false,
    val hasMore: Boolean = true,
    val error: String? = null,
)

@OptIn(ExperimentalCoroutinesApi::class)
class ChatStore internal constructor(
    private val repo: JsrRepository,
    private val local: JsrLocalStore,
    private val ws: WsSessionManager,
    private val scope: CoroutineScope,
    private val workspace: WorkspaceStore,
) {
    private val mutable = MutableStateFlow(ChatStoreState())
    val state = mutable.asStateFlow()
    private val cooldowns = MutableStateFlow(emptyMap<Long, Int>())
    private val window = MutableStateFlow(50L)

    init {
        scope.launch {
            repo.connectionState.collect { status -> mutable.update { it.copy(connectionState = status) } }
        }
        scope.launch {
            workspace.state.map { it.selectedChannelId }.distinctUntilChanged().collectLatest { id ->
                window.value = 50
                mutable.update { ChatStoreState(channelId = id, connectionState = it.connectionState,
                    slowmodeRemainingSec = cooldowns.value[id] ?: 0) }
                if (id == null) return@collectLatest
                coroutineScope {
                    launch {
                        window.flatMapLatest { repo.observeMessages(id, it) }.collect { rows ->
                            mutable.update { it.copy(messages = rows) }
                        }
                    }
                    launch {
                        local.observePendingUploads().collect { uploads ->
                            mutable.update { it.copy(pendingUploads = uploads.filter { row -> row.channel_id == id }) }
                        }
                    }
                    launch {
                        repo.typingByChannel.collect { typing ->
                            mutable.update { it.copy(typingUsers = typing[id].orEmpty()) }
                        }
                    }
                    launch {
                        cooldowns.collect { times ->
                            mutable.update { it.copy(slowmodeRemainingSec = times[id] ?: 0) }
                        }
                    }
                }
            }
        }
    }

    fun onComposerChange(text: String) {
        val chat = mutable.updateAndGet { it.copy(composerText = text) }
        val id = chat.channelId ?: return
        if (text.isNotBlank() && chat.connectionState == WsConnectionState.LIVE) {
            scope.launch {
                // WsSessionManager enforces the three-second throttle under its outbound lock.
                try { ws.sendTyping(id) } catch (_: IllegalStateException) { /* best effort */ }
            }
        }
    }

    fun setReplyTarget(messageId: Long?) = mutable.update { it.copy(replyingToMessageId = messageId) }

    private fun updateChannel(id: Long, change: (ChatStoreState) -> ChatStoreState) =
        mutable.update { if (it.channelId == id) change(it) else it }

    private fun action(
        id: Long? = state.value.channelId,
        onFailure: (ChatStoreState) -> ChatStoreState = { it },
        block: suspend (Long) -> Unit,
    ) {
        if (id == null) return
        updateChannel(id) { it.copy(error = null) }
        scope.launch {
            attempt({ error -> updateChannel(id) { onFailure(it).copy(error = error) } }) {
                block(id)
            }
        }
    }

    fun sendCurrentMessage(attachments: List<Attachment> = emptyList()) {
        fun canSend(chat: ChatStoreState) = chat.channelId != null && !chat.isSending &&
            chat.slowmodeRemainingSec == 0 && (chat.composerText.isNotBlank() || attachments.isNotEmpty())
        val draft = mutable.getAndUpdate { if (canSend(it)) it.copy(isSending = true) else it }
        if (!canSend(draft)) return
        val id = draft.channelId ?: return
        val seconds = workspace.state.value.channels.find { it.id == id }?.slowmode_sec?.toInt() ?: 0
        val files = attachments.toList()
        action(id, onFailure = { it.copy(isSending = false) }) {
            repo.sendMessage(id, draft.composerText, draft.replyingToMessageId, files)
            updateChannel(id) {
                it.copy(isSending = false, slowmodeRemainingSec = seconds,
                    composerText = if (it.composerText == draft.composerText) "" else it.composerText,
                    replyingToMessageId = it.replyingToMessageId.takeUnless { target -> target == draft.replyingToMessageId })
            }
            for (remaining in seconds downTo 1) {
                cooldowns.update { it + (id to remaining) }
                delay(1_000)
            }
            cooldowns.update { it - id }
        }
    }

    fun retryFailedMessage(clientNonce: String) = action { repo.retryMessage(it, clientNonce) }
    fun toggleReaction(messageId: Long, emoji: String) = action { repo.toggleReaction(it, messageId, emoji) }
    fun deleteMessage(messageId: Long) = action { repo.deleteMessage(it, messageId) }

    fun loadOlderHistory() {
        val chat = mutable.getAndUpdate {
            if (it.channelId != null && it.hasMore) it.copy(loadingHistory = true) else it
        }
        val id = chat.channelId ?: return
        if (chat.loadingHistory || !chat.hasMore) return
        action(id, onFailure = { it.copy(loadingHistory = false) }) {
            val before = chat.messages.mapNotNull { it.server_id }.minOrNull() ?: 0L
            val more = repo.loadOlderHistory(id, before)
            if (state.value.channelId == id) window.update { it + 50 }
            updateChannel(id) { it.copy(loadingHistory = false, hasMore = more) }
        }
    }

    fun submitReport(targetUserId: Long, channelId: Long, messageId: Long, reason: ReportReason, notes: String) =
        action(channelId) { repo.createReport(CreateReportRequest(targetUserId, channelId, messageId, reason, notes)) }
}
