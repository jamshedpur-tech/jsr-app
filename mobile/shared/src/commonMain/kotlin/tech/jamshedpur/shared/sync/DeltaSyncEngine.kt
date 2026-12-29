package tech.jamshedpur.shared.sync

import jsr.v1.*
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import tech.jamshedpur.shared.network.JsrApiClient
import tech.jamshedpur.shared.ws.WsConnectionState
import tech.jamshedpur.shared.ws.WsSessionManager

/** Construct once in the login scope, before connecting the socket. */
class DeltaSyncEngine(
    private val storage: SyncStorage,
    private val api: JsrApiClient,
    private val ws: WsSessionManager,
    private val scope: CoroutineScope,
    val queue: OptimisticSendQueue = OptimisticSendQueue(storage, api, ws, scope),
) {
    private val store = storage.store
    private val syncLock = Mutex()
    private val typing = MutableStateFlow<Map<Long, Set<Long>>>(emptyMap())
    val typingByChannel = typing.asStateFlow()
    private val failures = MutableSharedFlow<Exception>(extraBufferCapacity = 8)
    val errors = failures.asSharedFlow()

    init {
        scope.launch(start = CoroutineStart.UNDISPATCHED) {
            ws.events.collect { frame -> background { applyEvent(frame) } }
        }
        scope.launch(start = CoroutineStart.UNDISPATCHED) {
            ws.state.filter { it == WsConnectionState.LIVE }.conflate().collect {
                background { syncMissed() }
                background { queue.flushPending() }
            }
        }
        scope.launch(start = CoroutineStart.UNDISPATCHED) {
            ws.resyncRequired.collect { background { syncMissed() } }
        }
    }

    private suspend fun background(action: suspend () -> Unit) {
        try {
            action()
        } catch (e: Exception) {
            currentCoroutineContext().ensureActive()
            failures.tryEmit(e)
        }
    }

    suspend fun bootstrap() = syncLock.withLock {
        val snapshot = api.bootstrap()
        val user = requireNotNull(snapshot.user)
        val active = snapshot.channels.filter { it.kind != ChannelKind.CHANNEL_KIND_VOICE }
        // BootstrapResponse has no messages. Stage history before opening the write transaction.
        val history = active.associate { channel ->
            channel.id to api.getChannelHistory(channel.id, limit = 50).messages
        }
        store.transaction {
            check(storage.userId()?.let { it == user.id } != false) { "Use a separate database per account" }
            save(user, snapshot.server_time_ms)
            snapshot.communities.forEach { save(it, snapshot.server_time_ms) }
            val existing = storage.cursors().map { it.channel_id }.toSet()
            snapshot.channels.forEach { save(it) }
            for ((id, messages) in history) {
                for (message in messages) {
                    require(message.channel_id == id)
                    merge(message)
                }
                // A returning account may have a gap larger than this history window.
                if (id !in existing) {
                    advanceSyncCursor(id, messages.maxOfOrNull { it.id } ?: 0L)
                }
            }
        }
        ws.subscribeChannels(snapshot.channels.map { it.id }.toSet())
    }

    private suspend fun cursors() = store.transaction { storage.cursors() }

    internal suspend fun subscribe() = ws.subscribeChannels(cursors().map { it.channel_id }.toSet())

    // Only contiguous HTTP pages advance cursors. Live frames can overtake missing messages.
    suspend fun syncMissed() = syncLock.withLock {
        for (batch in cursors().chunked(32)) {
            var pending = batch
            while (pending.isNotEmpty()) {
                val response = api.sync(SyncRequest(pending))
                val requested = pending.associate { it.channel_id to it.last_seen_id }
                pending = store.transaction {
                    response.channels.mapNotNull { page ->
                        val id = page.channel_id
                        val start = requested.getValue(id)
                        var cursor = start
                        require(page.messages.size <= 100)
                        for (message in page.messages) {
                            require(message.channel_id == id && message.id > cursor)
                            merge(message)
                            cursor = message.id
                        }
                        if (cursor > start) advanceSyncCursor(id, cursor)
                        if (page.has_more) {
                            check(cursor > start) { "Sync page made no progress" }
                            SyncChannelCursor(id, cursor)
                        } else null
                    }
                }
            }
        }
    }

    private suspend fun applyEvent(frame: ServerFrame) {
        frame.message_ack?.let {
            store.reconcile(it)
            queue.confirmed(it.channel_id, it.client_nonce)
        }
        frame.message_created?.message?.let {
            val mine = store.transaction {
                merge(it)
                storage.userId() == it.author_id
            }
            if (mine) queue.confirmed(it.channel_id, it.client_nonce)
        }
        frame.message_updated?.message?.let {
            store.transaction { editMessage(it.body, it.edited_at_ms, it.channel_id, it.id) }
        }
        frame.message_deleted?.let { store.transaction { softDeleteMessage(it.channel_id, it.message_id) } }
        frame.reaction_updated?.let { storage.react(it) }
        frame.presence?.let { store.transaction { updatePresence(it.online.flag(), it.user_id) } }
        frame.typing?.let { pulse(it.channel_id, it.user_id) }
        frame.error?.let { queue.rejected(it) }
    }

    private val timers = mutableMapOf<Pair<Long, Long>, Job>()
    private val timerLock = Mutex()

    private suspend fun pulse(channel: Long, user: Long) = timerLock.withLock {
        val key = channel to user
        timers.remove(key)?.cancel()
        typing.update { it + (channel to (it[channel].orEmpty() + user)) }
        timers[key] = scope.launch {
            delay(6_000)
            timerLock.withLock {
                ensureActive()
                timers.remove(key)
                typing.update {
                    val remaining = it[channel].orEmpty() - user
                    if (remaining.isEmpty()) it - channel else it + (channel to remaining)
                }
            }
        }
    }
}
