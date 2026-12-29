package tech.jamshedpur.shared.sync

import jsr.v1.*
import kotlinx.coroutines.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import tech.jamshedpur.shared.network.ApiException
import tech.jamshedpur.shared.network.JsrApiClient
import tech.jamshedpur.shared.ws.WsConnectionState
import tech.jamshedpur.shared.ws.WsSessionManager
import kotlin.time.Clock
import kotlin.uuid.Uuid

/** One queue per session. The database is the durable queue, including after process death. */
class OptimisticSendQueue(
    private val storage: SyncStorage,
    private val api: JsrApiClient,
    private val ws: WsSessionManager,
    private val scope: CoroutineScope,
    private val ackTimeoutMs: Long = 5_000,
) {
    private val store = storage.store
    private val lock = Mutex()
    private enum class Outcome { CONFIRMED, REJECTED, FALLBACK }
    private class Attempt {
        var retry = false
        var seq: Int? = null
        val result = CompletableDeferred<Outcome>()
    }
    private val sending = mutableMapOf<Pair<Long, String>, Attempt>()

    suspend fun sendMessage(
        channelId: Long,
        body: String,
        replyToId: Long? = null,
        attachments: List<Attachment> = emptyList(),
    ): String {
        val nonce = Uuid.random().toString()
        store.transaction {
            val user = selectLocalUser(checkNotNull(storage.userId())).executeAsOne()
            insertOptimistic(channelId, user.id, user.handle, user.display_name, user.avatar_key,
                user.verified_badge, nonce, body, replyToId, Attachment.ADAPTER.pack(attachments),
                Clock.System.now().toEpochMilliseconds())
        }
        schedule(channelId to nonce)
        return nonce
    }

    suspend fun retryMessage(channelId: Long, clientNonce: String) {
        storage.retry(channelId, clientNonce)
        schedule(channelId to clientNonce)
    }

    suspend fun flushPending() {
        val pending = store.transaction { storage.userId()?.let(storage::pending).orEmpty() }
        pending.forEach { schedule(it) }
    }

    internal suspend fun confirmed(channel: Long, nonce: String) {
        lock.withLock { sending[channel to nonce]?.result?.complete(Outcome.CONFIRMED) }
    }

    internal suspend fun rejected(error: ErrorFrame) {
        lock.withLock {
            val outcome = when (error.code) {
                ErrorCode.ERROR_CODE_FORBIDDEN, ErrorCode.ERROR_CODE_NOT_FOUND,
                ErrorCode.ERROR_CODE_INVALID_ARGUMENT, ErrorCode.ERROR_CODE_RATE_LIMITED -> Outcome.REJECTED
                else -> Outcome.FALLBACK
            }
            sending.values.firstOrNull { it.seq == error.ref_seq }?.result?.complete(outcome)
        }
    }

    private fun schedule(key: Pair<Long, String>) {
        scope.launch {
            try {
                sendPending(key)
            } catch (ce: CancellationException) {
                throw ce
            } catch (t: Throwable) {
                val failure = runCatching {
                    store.transaction { markFailed(key.first, key.second) }
                }.exceptionOrNull()
                if (failure is CancellationException) throw failure
            }
        }
    }

    private suspend fun sendPending(key: Pair<Long, String>) {
        val attempt = Attempt()
        lock.withLock {
            sending[key]?.let {
                // A reconnect or manual retry can race the end of an HTTP attempt.
                it.retry = true
                return
            }
            sending[key] = attempt
        }
        try {
            val request = pendingRequest(key) ?: return
            if (ws.state.value == WsConnectionState.LIVE) {
                val queued = try {
                    lock.withLock { attempt.seq = ws.sendMessage(request) }
                    true
                } catch (_: IllegalStateException) {
                    false // Socket closed or its outbound buffer filled.
                }
                if (queued) {
                    when (withTimeoutOrNull(ackTimeoutMs) { attempt.result.await() }) {
                        Outcome.CONFIRMED -> return
                        Outcome.REJECTED -> {
                            store.transaction { markFailed(key.first, key.second) }
                            return
                        }
                        Outcome.FALLBACK, null -> Unit
                    }
                }
            }
            // A sync page or late frame may already have committed this nonce.
            if (pendingRequest(key) == null) return
            val sent = try {
                api.sendMessage(request)
            } catch (ce: CancellationException) {
                throw ce
            } catch (e: Exception) {
                currentCoroutineContext().ensureActive()
                val permanent = e is ApiException && e.status.value in 400..499 &&
                    e.status.value !in setOf(408, 425, 429)
                // Only offline transient failures can wait for a future LIVE transition.
                if (permanent || ws.state.value == WsConnectionState.LIVE) {
                    store.transaction { markFailed(key.first, key.second) }
                }
                return
            }
            require(sent.channel_id == key.first && sent.client_nonce == key.second)
            store.transaction { merge(sent) }
        } finally {
            withContext(NonCancellable) {
                lock.withLock { sending.remove(key) }
                if (attempt.retry) schedule(key)
            }
        }
    }

    private suspend fun pendingRequest(key: Pair<Long, String>) = store.transaction {
        selectMessage(key.first, key.second).executeAsOneOrNull()
            ?.takeIf { it.status == "PENDING" && it.author_id == storage.userId() }
            ?.let {
                SendMessageRequest(it.channel_id, it.client_nonce, it.body, it.reply_to_id ?: 0,
                    Attachment.ADAPTER.unpack(it.attachments_json))
            }
    }
}
