package tech.jamshedpur.shared.ws

import app.cash.turbine.test
import jsr.v1.*
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.test.*
import tech.jamshedpur.shared.network.InMemoryTokenStorage
import tech.jamshedpur.shared.network.StoredTokens
import tech.jamshedpur.shared.ws.WsConnectionState.*
import kotlin.test.*

@OptIn(ExperimentalCoroutinesApi::class)
class WsSessionManagerTest {
    private class Socket : WsTransport.Connection {
        val sent = mutableListOf<ClientFrame>()
        val incoming = Channel<ServerFrame>(Channel.UNLIMITED)
        var closed = false
        var failWrites = false

        override suspend fun send(frame: ClientFrame) {
            check(!closed && !failWrites)
            sent.add(frame)
        }

        override suspend fun receive() = incoming.receive()

        override suspend fun close() {
            closed = true
            incoming.close()
        }
    }

    private val sockets = mutableListOf<Socket>()
    private val socket get() = sockets.last()
    private val tokens = InMemoryTokenStorage(StoredTokens("token", "refresh", 0, "device"))

    private fun TestScope.manager(transport: WsTransport = WsTransport { Socket().also(sockets::add) }) =
        WsSessionManager(backgroundScope, transport, tokens, jitterMs = { 0 }, nowMs = { currentTime })

    private fun TestScope.tick(ms: Long) {
        advanceTimeBy(ms)
        runCurrent()
    }

    private suspend fun TestScope.authenticate(manager: WsSessionManager, interval: Int = 0) {
        manager.connect()
        runCurrent()
        socket.incoming.send(ServerFrame(auth_ok = AuthOk(heartbeat_interval_ms = interval)))
        runCurrent()
        assertEquals(LIVE, manager.state.value)
    }

    @Test
    fun handshakeAndExplicitDisconnect() = runTest {
        val manager = manager()
        manager.state.test {
            assertEquals(DISCONNECTED, awaitItem())
            manager.connect()
            manager.connect()
            runCurrent()
            assertEquals(CONNECTING, awaitItem())
            assertEquals(AUTHENTICATING, awaitItem())
            assertEquals(AuthRequest("token", "device"), sockets.single().sent.single().auth)
            socket.incoming.send(ServerFrame(auth_ok = AuthOk()))
            assertEquals(LIVE, awaitItem())
            manager.disconnect()
            assertEquals(DISCONNECTED, awaitItem())
            assertTrue(socket.closed)
            manager.onAppForegrounded()
            tick(60_000)
            assertEquals(1, sockets.size)
        }
    }

    @Test
    fun authDeadlineAndUnexpectedFirstFrame() = runTest {
        val manager = manager()
        manager.connect()
        tick(4_999)
        assertEquals(AUTHENTICATING, manager.state.value)
        tick(1)
        assertEquals(BACKOFF, manager.state.value)
        assertTrue(socket.closed)
        tick(1_000)
        socket.incoming.send(ServerFrame(pong = PongFrame()))
        runCurrent()
        assertEquals(BACKOFF, manager.state.value)
        assertTrue(socket.closed)
    }

    @Test
    fun exponentialRetriesCapAndResetOnLive() = runTest {
        val attempts = mutableListOf<Long>()
        val manager = manager {
            attempts.add(currentTime)
            if (attempts.size <= 7) error("offline")
            Socket().also(sockets::add)
        }
        manager.connect()
        runCurrent()
        for (seconds in listOf(1, 2, 4, 8, 16, 30, 30)) {
            val count = attempts.size
            assertEquals(BACKOFF, manager.state.value)
            tick(seconds * 1000L - 1)
            assertEquals(count, attempts.size)
            tick(1)
            assertEquals(count + 1, attempts.size)
        }
        authenticate(manager)
        socket.incoming.close(WsTransport.Closed(1000))
        tick(999)
        assertEquals(BACKOFF, manager.state.value)
        tick(1)
        assertEquals(AUTHENTICATING, manager.state.value)
    }

    @Test
    fun cappedBackoffStillAddsJitter() = runTest {
        var attempts = 0
        val manager = WsSessionManager(
            backgroundScope,
            WsTransport {
                attempts++
                error("offline")
            },
            tokens,
            jitterMs = { it / 10 },
            nowMs = { currentTime },
        )
        manager.connect()
        tick(34_100) // First five retries total 31 seconds plus 10% jitter.
        assertEquals(6, attempts)
        tick(32_999)
        assertEquals(6, attempts)
        tick(1)
        assertEquals(7, attempts)
    }

    @Test
    fun idleWatchdogClosesAfter45SecondsDespiteOutgoingPing() = runTest {
        val manager = manager()
        authenticate(manager)
        tick(30_000)
        assertEquals(PingFrame(30_000), socket.sent.last().ping)
        tick(14_999)
        assertEquals(LIVE, manager.state.value)
        tick(1)
        assertTrue(socket.closed)
        assertEquals(BACKOFF, manager.state.value)
        tick(1_000)
        assertEquals(2, sockets.size)
    }

    @Test
    fun negotiatedIntervalPongAndOtherTrafficExtendDeadline() = runTest {
        val manager = manager()
        authenticate(manager, 10_000)
        tick(10_000)
        val ping = assertNotNull(socket.sent.last().ping)
        tick(37)
        val pong = ServerFrame(pong = PongFrame(ping.client_time_ms))
        manager.events.test {
            socket.incoming.send(pong)
            assertEquals(pong, awaitItem())
            assertEquals(37L, manager.latencyMs.value)
            tick(44_999)
            val event = ServerFrame(message_ack = MessageAck(ref_seq = 7))
            socket.incoming.send(event)
            assertEquals(event, awaitItem())
            tick(44_999)
            assertEquals(LIVE, manager.state.value)
            tick(1)
            assertEquals(BACKOFF, manager.state.value)
            assertNull(manager.latencyMs.value)
        }
    }

    @Test
    fun longHeartbeatGetsFifteenSecondsOfGrace() = runTest {
        val manager = manager()
        authenticate(manager, 60_000)
        tick(74_999)
        assertEquals(LIVE, manager.state.value)
        assertEquals(PingFrame(60_000), socket.sent.last().ping)
        tick(1)
        assertEquals(BACKOFF, manager.state.value)
    }

    @Test
    fun resyncReplaysToLateCollectorAfterClose4008() = runTest {
        val manager = manager()
        authenticate(manager)
        socket.incoming.close(WsTransport.Closed(4008))
        runCurrent()
        assertTrue(socket.closed)
        manager.resyncRequired.test { assertEquals("4008", awaitItem()) }
    }

    @Test
    fun forceResyncClampsServerDelayToThirtySeconds() = runTest {
        val manager = manager()
        authenticate(manager)
        socket.incoming.send(ServerFrame(force_resync = ForceResync("gap", 35_000)))
        runCurrent()
        assertTrue(socket.closed)
        manager.resyncRequired.test { assertEquals("gap", awaitItem()) }
        tick(29_999)
        assertEquals(BACKOFF, manager.state.value)
        assertEquals(1, sockets.size)
        tick(1)
        assertEquals(2, sockets.size)
    }

    @Test
    fun close4008ResubscribesAfterFreshAuthentication() = runTest {
        val manager = manager()
        manager.subscribeChannels(setOf(7, 9))
        authenticate(manager)
        assertEquals(listOf(7L, 9L), socket.sent.last().subscribe?.channel_ids)
        manager.subscribeChannels(setOf(10))
        runCurrent()
        assertEquals(listOf(10L), socket.sent.last().subscribe?.channel_ids)
        manager.resyncRequired.test {
            socket.incoming.close(WsTransport.Closed(4008))
            assertEquals("4008", awaitItem())
            tokens.write(StoredTokens("rotated", "refresh", 0, "device"))
            tick(1_000)
            assertEquals("rotated", socket.sent.single().auth?.access_token)
            authenticate(manager)
            assertEquals(listOf(10L), socket.sent[1].subscribe?.channel_ids)
        }
    }

    @Test
    fun drainCanBeCancelledOrCompleted() = runTest {
        val manager = manager()
        authenticate(manager)
        manager.onAppBackgrounded()
        assertEquals(DRAINING, manager.state.value)
        tick(4_999)
        manager.onAppForegrounded()
        tick(1)
        assertEquals(LIVE, manager.state.value)
        assertFalse(sockets.single().closed)
        manager.onAppBackgrounded()
        tick(4_999)
        assertFalse(socket.closed)
        tick(1)
        assertTrue(socket.closed)
        assertEquals(DISCONNECTED, manager.state.value)
        manager.onAppForegrounded()
        runCurrent()
        assertEquals(2, sockets.size)
        assertEquals(AUTHENTICATING, manager.state.value)
    }

    @Test
    fun writeFailureStopsReaderAndDoesNotReplayMessages() = runTest {
        val manager = manager()
        authenticate(manager)
        socket.failWrites = true
        manager.sendMessage(SendMessageRequest(body = "pending"))
        runCurrent()
        assertTrue(socket.closed)
        assertEquals(BACKOFF, manager.state.value)
        tick(1_000)
        authenticate(manager)
        assertNotNull(socket.sent.single().auth)
    }

    @Test
    fun foregroundRespectsRemainingServerDelayAfterTeardown() = runTest {
        val manager = manager()
        authenticate(manager)
        socket.incoming.send(ServerFrame(force_resync = ForceResync("gap", 8_000)))
        runCurrent()
        manager.onAppBackgrounded()
        tick(5_000)
        assertEquals(DISCONNECTED, manager.state.value)
        manager.onAppForegrounded()
        tick(2_999)
        assertEquals(BACKOFF, manager.state.value)
        assertEquals(1, sockets.size)
        tick(1)
        assertEquals(2, sockets.size)
    }

    @Test
    fun orderedMessagesReadAckAndTypingThrottle() = runTest {
        val manager = manager()
        val message = SendMessageRequest(channel_id = 9, body = "hello")
        assertFailsWith<IllegalStateException> { manager.sendMessage(message) }
        authenticate(manager)
        val first = manager.sendMessage(message)
        manager.sendAckRead(9, 100)
        manager.sendTyping(9)
        tick(2_999)
        manager.sendTyping(9)
        tick(1)
        manager.sendTyping(9)
        val second = manager.sendMessage(message)
        runCurrent()
        assertEquals(message, socket.sent[1].send_message)
        assertEquals(first, socket.sent[1].seq)
        assertEquals(AckReadRequest(9, 100), socket.sent[2].ack_read)
        assertEquals(2, socket.sent.count { it.typing == TypingPulse(9) })
        assertEquals(second, socket.sent.last().seq)
        assertTrue(socket.sent.zipWithNext().all { (a, b) -> a.seq < b.seq })
    }
}
