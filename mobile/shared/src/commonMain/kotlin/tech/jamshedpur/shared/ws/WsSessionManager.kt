package tech.jamshedpur.shared.ws

import jsr.v1.*
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.BufferOverflow
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import tech.jamshedpur.shared.network.TokenStorage
import kotlin.random.Random
import kotlin.time.TimeSource

enum class WsConnectionState { DISCONNECTED, CONNECTING, AUTHENTICATING, LIVE, DRAINING, BACKOFF }

/** One manager per login. The supplied scope owns the connection and drain timer. */
class WsSessionManager(
    private val scope: CoroutineScope,
    private val transport: WsTransport,
    private val tokens: TokenStorage,
    private val jitterMs: (Long) -> Long = { Random.nextLong(it / 5 + 1) },
    private val nowMs: () -> Long = monotonicClock(),
) {
    private val status = MutableStateFlow(WsConnectionState.DISCONNECTED)
    private val frames = MutableSharedFlow<ServerFrame>(
        extraBufferCapacity = 64,
        onBufferOverflow = BufferOverflow.DROP_OLDEST,
    )
    private val resync = MutableSharedFlow<String>(
        replay = 1,
        extraBufferCapacity = 16,
        onBufferOverflow = BufferOverflow.DROP_OLDEST,
    )
    private val latency = MutableStateFlow<Long?>(null)
    val state = status.asStateFlow()
    /** Live frames only. Slow collectors can miss the oldest buffered frames. */
    val events = frames.asSharedFlow()
    val resyncRequired = resync.asSharedFlow()
    val latencyMs = latency.asStateFlow()

    // Lifecycle calls may join the worker. The worker only takes the short-lived data lock.
    private val lifecycle = Mutex()
    private var worker: Job? = null
    private var drain: Job? = null
    private var wanted = false
    private val data = Mutex()
    private var phase = WsConnectionState.DISCONNECTED
    private var draining = false
    private var outbound: Channel<Outbound>? = null
    private var seq = 0
    private var subscribedChannelIds = emptySet<Long>()
    private var mapSubscribed = false
    /** Completes once this session's subscribe_map frame is on the socket, or the session ends. */
    private var mapWritten: CompletableDeferred<Unit>? = null
    /** Write acks issued in the current session. Teardown releases any the socket never wrote. */
    private val writeAcks = mutableListOf<CompletableDeferred<Unit>>()
    private var lastTyping: Long? = null
    private var retryAt = 0L

    private fun transition(next: WsConnectionState) {
        phase = next
        status.value = if (draining) WsConnectionState.DRAINING else next
    }

    suspend fun connect() = lifecycle.withLock {
        wanted = true
        start()
    }

    private suspend fun start() {
        drain?.cancel()
        drain = null
        data.withLock {
            draining = false
            transition(phase)
        }
        if (worker?.isActive != true) worker = scope.launch { runSession() }
    }

    suspend fun disconnect() = lifecycle.withLock {
        wanted = false
        drain?.cancel()
        drain = null
        stop()
    }

    private suspend fun stop() {
        worker?.cancelAndJoin()
        worker = null
        data.withLock {
            draining = false
            transition(WsConnectionState.DISCONNECTED)
        }
    }

    suspend fun onAppBackgrounded() = lifecycle.withLock {
        if (!wanted || drain != null) return@withLock
        data.withLock {
            draining = true
            transition(phase)
        }
        drain = scope.launch {
            delay(5_000)
            lifecycle.withLock {
                ensureActive()
                stop()
            }
        }
    }

    suspend fun onAppForegrounded() = lifecycle.withLock {
        if (wanted) start()
    }

    /** Replace the desired set, including while offline. */
    suspend fun subscribeChannels(ids: Set<Long>) = data.withLock {
        val snapshot = ids.toSet()
        if (outbound != null) enqueue { subscription(it, snapshot) }
        subscribedChannelIds = snapshot
    }

    private fun subscription(seq: Int, ids: Set<Long>) =
        ClientFrame(seq, subscribe = SubscribeChannelsRequest(ids.toList()))

    /**
     * Records the desired Radar subscription, including while offline. Reconnects re-send it.
     * While connected this returns only after the frame is written to the socket, so an HTTP sync
     * started afterwards cannot outrun it. If the socket dies first it returns once the session is
     * torn down; the next session re-sends the frame before it reports LIVE.
     */
    suspend fun subscribeMap() {
        val written = data.withLock {
            if (!mapSubscribed) {
                if (outbound != null) mapWritten = enqueueWritten { mapSubscription(it) }
                mapSubscribed = true
            }
            mapWritten
        }
        written?.await()
    }

    suspend fun unsubscribeMap() {
        data.withLock {
            if (!mapSubscribed) return@withLock
            mapSubscribed = false
            mapWritten = null
            if (outbound == null) return@withLock
            try {
                enqueue { ClientFrame(it, unsubscribe_map = UnsubscribeMapRequest(MAP_REGION)) }
            } catch (_: IllegalStateException) {
                // A full queue means a dying socket. The next session starts unsubscribed.
            }
        }
    }

    private fun mapSubscription(seq: Int) = ClientFrame(seq, subscribe_map = SubscribeMapRequest(MAP_REGION))

    /** Returns the correlation sequence once queued. Offline or full queues fail immediately. */
    suspend fun sendMessage(req: SendMessageRequest): Int = data.withLock {
        enqueue { ClientFrame(it, send_message = req) }
    }

    suspend fun sendAckRead(channelId: Long, messageId: Long) {
        data.withLock { enqueue { ClientFrame(it, ack_read = AckReadRequest(channelId, messageId)) } }
    }

    suspend fun sendTyping(channelId: Long) = data.withLock {
        val now = nowMs()
        if (lastTyping?.let { now - it < 3_000 } == true) return@withLock
        enqueue { ClientFrame(it, typing = TypingPulse(channelId)) }
        lastTyping = now
    }

    private class Outbound(val frame: ClientFrame, val written: CompletableDeferred<Unit>?)

    // Allocate and enqueue under the same lock so concurrent callers preserve wire order.
    private fun enqueue(build: (Int) -> ClientFrame): Int = push(build, null)

    /** Like [enqueue], but the returned ack completes once the writer has sent the frame. */
    private fun enqueueWritten(build: (Int) -> ClientFrame): CompletableDeferred<Unit> {
        val written = CompletableDeferred<Unit>()
        push(build, written)
        writeAcks.removeAll { it.isCompleted }
        writeAcks += written
        return written
    }

    private fun push(build: (Int) -> ClientFrame, written: CompletableDeferred<Unit>?): Int {
        val queue = checkNotNull(outbound) { "WebSocket is offline" }
        check(queue.trySend(Outbound(build(++seq), written)).isSuccess) { "WebSocket queue full" }
        return seq
    }

    private suspend fun runSession() {
        var backoff = 1_000L
        try {
            while (currentCoroutineContext().isActive) {
                if (retryAt > nowMs()) {
                    data.withLock { transition(WsConnectionState.BACKOFF) }
                    delay(retryAt - nowMs())
                }
                status.first { it != WsConnectionState.DRAINING }
                data.withLock { transition(WsConnectionState.CONNECTING) }
                var signal: ForceResync? = null
                var socket: WsTransport.Connection? = null
                try {
                    socket = transport.open()
                    val auth = authenticate(socket)
                    backoff = 1_000L
                    live(socket, auth)
                } catch (closed: WsTransport.Closed) {
                    if (closed.code == 4008) signal = ForceResync(closed.reason.ifBlank { "4008" })
                } catch (forced: Resync) {
                    signal = forced.request
                } catch (_: Exception) {
                    currentCoroutineContext().ensureActive()
                } finally {
                    val retry = currentCoroutineContext().isActive
                    if (retry) {
                        val minimum = (signal?.retry_after_ms?.toUInt()?.toLong() ?: 0L)
                            .coerceIn(0L, 30_000L)
                        // The base is capped, but jitter still spreads retries at the cap.
                        val wait = backoff + jitterMs(backoff)
                        retryAt = nowMs() + maxOf(minimum, wait)
                        backoff = minOf(backoff * 2, 30_000)
                    }
                    withContext(NonCancellable) {
                        data.withLock {
                            outbound = null
                            latency.value = null
                            transition(if (retry) WsConnectionState.BACKOFF else WsConnectionState.DISCONNECTED)
                            // Unwritten frames die with the socket. Waiters resume and see the state
                            // above, not LIVE. mapSubscribed stays set, so the next session re-sends it.
                            writeAcks.forEach { it.complete(Unit) }
                            writeAcks.clear()
                            mapWritten = null
                        }
                        try {
                            withTimeoutOrNull(1_000) { socket?.close() }
                        } catch (_: Exception) {
                            // A failed socket may already be closed.
                        }
                    }
                }
                signal?.let { resync.emit(it.reason) }
            }
        } finally {
            withContext(NonCancellable) {
                data.withLock { transition(WsConnectionState.DISCONNECTED) }
            }
        }
    }

    private class Resync(val request: ForceResync) : Exception()

    private suspend fun receive(socket: WsTransport.Connection): ServerFrame {
        val frame = socket.receive()
        frame.force_resync?.let { throw Resync(it) }
        return frame
    }

    private suspend fun authenticate(socket: WsTransport.Connection): AuthOk = withTimeout(5_000) {
        val credentials = checkNotNull(tokens.read())
        val request = data.withLock {
            transition(WsConnectionState.AUTHENTICATING)
            ClientFrame(++seq, auth = AuthRequest(credentials.accessToken, credentials.deviceId))
        }
        socket.send(request)
        checkNotNull(receive(socket).auth_ok) { "Expected AuthOk" }
    }

    private suspend fun live(socket: WsTransport.Connection, auth: AuthOk) = coroutineScope {
        val queue = Channel<Outbound>(64)
        val resubscribed = data.withLock {
            outbound = queue
            buildList {
                if (subscribedChannelIds.isNotEmpty()) add(enqueueWritten { subscription(it, subscribedChannelIds) })
                if (mapSubscribed) add(enqueueWritten { mapSubscription(it) }.also { mapWritten = it })
            }
        }
        // LIVE starts HTTP syncs, so publish it only once the subscriptions are on the socket.
        launch {
            resubscribed.awaitAll()
            data.withLock { transition(WsConnectionState.LIVE) }
        }
        launch {
            try {
                for (item in queue) {
                    socket.send(item.frame)
                    item.written?.complete(Unit)
                }
            } catch (cancelled: CancellationException) {
                // Transport-local cancellation must also stop the reader and heartbeat.
                ensureActive()
                throw IllegalStateException("Socket writer cancelled", cancelled)
            }
        }
        val intervalMs = auth.heartbeat_interval_ms.toUInt().toLong().takeIf { it > 0 } ?: 30_000L
        val silenceTimeoutMs = maxOf(45_000L, intervalMs + 15_000L)
        launch {
            while (isActive) {
                delay(intervalMs)
                data.withLock { enqueue { ClientFrame(it, ping = PingFrame(nowMs())) } }
            }
        }
        while (isActive) {
            val frame = withTimeout(silenceTimeoutMs) { receive(socket) }
            frame.pong?.let { latency.value = (nowMs() - it.client_time_ms).coerceAtLeast(0) }
            frames.tryEmit(frame)
        }
    }
}

private const val MAP_REGION = "jsr"

private fun monotonicClock(): () -> Long {
    val origin = TimeSource.Monotonic.markNow()
    return { origin.elapsedNow().inWholeMilliseconds }
}
