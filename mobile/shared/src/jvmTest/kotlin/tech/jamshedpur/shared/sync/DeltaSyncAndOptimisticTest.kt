package tech.jamshedpur.shared.sync

import app.cash.turbine.test
import io.ktor.client.engine.mock.*
import io.ktor.http.*
import jsr.v1.*
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.channels.Channel as Pipe
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.*
import tech.jamshedpur.shared.db.DatabaseDriverFactory
import tech.jamshedpur.shared.db.JsrDatabase
import tech.jamshedpur.shared.db.JsrLocalStore
import tech.jamshedpur.shared.network.*
import tech.jamshedpur.shared.ws.*
import java.util.UUID
import kotlin.test.*

@OptIn(ExperimentalCoroutinesApi::class)
class DeltaSyncAndOptimisticTest {
    private fun message(id: Long, nonce: String = "server-$id") =
        Message(id, 7, 1, client_nonce = nonce, body = "canonical", created_at_ms = 100 + id)

    private inline fun Fixture.useFixture(block: (Fixture) -> Unit) {
        try { block(this) } finally { dispose() }
    }

    private inner class Fixture(val test: TestScope) : WsTransport.Connection {
        val dispatcher = StandardTestDispatcher(test.testScheduler)
        val driver = DatabaseDriverFactory().createDriver()
        val store = JsrLocalStore(JsrDatabase(driver), dispatcher)
        val storage = SyncStorage(driver, store)
        val tokens = InMemoryTokenStorage(StoredTokens("token", "refresh", 0, "device"))
        val sent = mutableListOf<ClientFrame>()
        val incoming = Pipe<ServerFrame>(Pipe.UNLIMITED)
        val httpSends = mutableListOf<SendMessageRequest>()
        val cursors = mutableListOf<Long>()
        val batches = mutableListOf<List<SyncChannelCursor>>()
        var syncPage: (Long) -> SyncChannelMessages = { SyncChannelMessages(7) }
        var responseNonce: String? = null
        var status = HttpStatusCode.OK
        var history = listOf(message(10))
        val engine = MockEngine.create {
            dispatcher = this@Fixture.dispatcher
            addHandler { req ->
                when (req.url.encodedPath) {
                    "/v1/bootstrap" -> respond(BootstrapResponse(
                        UserProfile(1, "me"), listOf(Community(2, "city", "City")),
                        listOf(Channel(7, 2, "general", last_message_id = 10, last_read_id = 8)),
                    ).encode())
                    "/v1/channels/7/history" -> respond(HistoryResponse(history).encode())
                    "/v1/sync" -> {
                        assertEquals(HttpMethod.Post, req.method)
                        val batch = SyncRequest.ADAPTER.decode(req.body.toByteArray()).cursors
                        batches.add(batch)
                        respond(SyncResponse(batch.map { cursor ->
                            if (cursor.channel_id == 7L) {
                                cursors.add(cursor.last_seen_id)
                                syncPage(cursor.last_seen_id)
                            } else SyncChannelMessages(cursor.channel_id)
                        }).encode())
                    }
                    "/v1/messages" -> {
                        val request = SendMessageRequest.ADAPTER.decode(req.body.toByteArray())
                        httpSends.add(request)
                        respond(message(20, responseNonce ?: request.client_nonce).encode(), status)
                    }
                    else -> error(req.url.toString())
                }
            }
        }
        val api = JsrApiClient("https://example.test", tokens, engine)
        val ws = WsSessionManager(test.backgroundScope, WsTransport { this }, tokens, { 0 }, { test.currentTime })
        val sync = DeltaSyncEngine(storage, api, ws, test.backgroundScope)

        override suspend fun send(frame: ClientFrame) {
            sent.add(frame)
            if (frame.auth != null) incoming.send(ServerFrame(auth_ok = AuthOk(1)))
        }
        override suspend fun receive() = incoming.receive()
        override suspend fun close() = Unit
        fun dispose() {
            api.close()
            engine.close()
            driver.close()
        }

        suspend fun live() {
            sync.bootstrap()
            ws.connect()
            test.runCurrent()
            assertEquals(WsConnectionState.LIVE, ws.state.value)
        }

        fun emit(frame: ServerFrame) {
            incoming.trySend(frame).getOrThrow()
            test.runCurrent()
        }
    }

    @Test
    fun bootstrapCommitsHistoryAndReadStateTogether() = runTest {
        Fixture(this).useFixture { f ->
            f.history = listOf(message(10).copy(channel_id = 9))
            assertFailsWith<IllegalArgumentException> { f.sync.bootstrap() }
            assertTrue(f.store.observeCommunities().first().isEmpty())
            f.history = listOf(message(10))
            f.live()
            assertEquals("City", f.store.observeCommunities().first().single().name)
            assertEquals("general", f.store.observeChannels(2).first().single().name)
            assertEquals(10L, f.store.observeMessages(7).first().single().server_id)
            assertEquals("me", f.store.transaction { selectLocalUser(1).executeAsOne().handle })
            val state = assertNotNull(f.store.observeReadState(7).first())
            assertEquals(8L, state.last_read_id)
            assertEquals(10L, state.last_synced_id)
            assertEquals(listOf(7L), f.sent.mapNotNull { it.subscribe }.single().channel_ids)
        }
    }

    @Test fun ackFirst() = delivery(true)
    @Test fun createdFirst() = delivery(false)

    private fun delivery(ackFirst: Boolean) = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            f.store.observeMessages(7).test {
                assertEquals(1, awaitItem().size)
                val nonce = f.sync.queue.sendMessage(7, "draft")
                assertEquals(4, UUID.fromString(nonce).version())
                val pending = awaitItem().first()
                assertEquals("PENDING", pending.status)
                runCurrent()
                assertEquals(nonce, f.sent.single { it.send_message != null }.send_message?.client_nonce)
                val ack = ServerFrame(message_ack = MessageAck(0, nonce, 7, 11, 100))
                val created = ServerFrame(message_created = MessageCreated(message(11, nonce)))
                f.emit(if (ackFirst) ack else created)
                assertEquals("SENT", awaitItem().first().status)
                f.emit(if (ackFirst) created else ack)
                if (ackFirst) assertEquals("canonical", awaitItem().first().body)
                f.emit(created)
                advanceTimeBy(6_000)
                expectNoEvents()
                assertTrue(f.httpSends.isEmpty())
                val rows = f.store.observeMessages(7).first()
                assertEquals(2, rows.size)
                val row = rows.single { it.client_nonce == nonce }
                assertEquals(pending.local_id, row.local_id)
                assertEquals(111L, row.created_at_ms)
                assertEquals("canonical", row.body)
            }
        }
    }

    @Test
    fun forceResyncPagesAndReconnectFillGapBelowLiveFrame() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            f.emit(ServerFrame(message_created = MessageCreated(message(14))))
            f.syncPage = { cursor ->
                SyncChannelMessages(7, listOf(message(cursor + 1)), has_more = cursor == 10L)
            }
            f.emit(ServerFrame(force_resync = ForceResync("gap")))
            assertEquals(listOf(10L, 10L, 11L), f.cursors)
            advanceTimeBy(1_000)
            runCurrent()
            assertEquals(12L, f.cursors.last())
            assertEquals((14L downTo 10L).toList(), f.store.observeMessages(7).first().map { it.server_id })
            assertEquals(13L, f.store.observeReadState(7).first()?.last_synced_id)
        }
    }

    @Test
    fun offlineFailureRetriesSamePayloadAndFlushesOnLive() = runTest {
        Fixture(this).useFixture { f ->
            f.sync.bootstrap()
            f.status = HttpStatusCode.BadRequest
            val attachment = Attachment("key", "url")
            val nonce = f.sync.queue.sendMessage(7, "draft", 10, listOf(attachment))
            runCurrent()
            assertEquals("FAILED", f.store.observeMessages(7).first().first().status)
            f.status = HttpStatusCode.ServiceUnavailable
            f.sync.queue.retryMessage(7, nonce)
            runCurrent()
            assertEquals("PENDING", f.store.observeMessages(7).first().first().status)
            f.ws.connect()
            runCurrent()
            val request = SendMessageRequest(7, nonce, "draft", 10, listOf(attachment))
            assertEquals(listOf(request, request), f.httpSends)
            assertEquals(request, f.sent.last().send_message)
            f.emit(ServerFrame(message_ack = MessageAck(0, nonce, 7, 11, 100)))
            assertEquals("SENT", f.store.observeMessages(7).first().first().status)
        }
    }

    @Test
    fun socketTimeoutFallsBackOnce() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            val nonce = f.sync.queue.sendMessage(7, "slow")
            advanceTimeBy(5_001)
            runCurrent()
            assertEquals(nonce, f.httpSends.single().client_nonce)
            assertEquals(20L, f.store.observeMessages(7).first().first().server_id)
        }
    }

    @Test
    fun mismatchedFallbackNonceFailsWithoutEscapingTheSendCoroutine() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            f.responseNonce = "unexpected"
            val nonce = f.sync.queue.sendMessage(7, "draft")
            advanceTimeBy(5_001)
            runCurrent()
            assertEquals(nonce, f.httpSends.single().client_nonce)
            assertEquals("FAILED", f.store.transaction { selectMessage(7, nonce).executeAsOne().status })
            assertNull(f.store.transaction { selectMessage(7, "unexpected").executeAsOneOrNull() })
        }
    }

    @Test
    fun liveTimeoutAndTransientHttpFailureAllowManualRetry() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            for (status in listOf(HttpStatusCode.TooManyRequests, HttpStatusCode.ServiceUnavailable)) {
                f.status = status
                val nonce = f.sync.queue.sendMessage(7, "draft")
                advanceTimeBy(5_001)
                runCurrent()
                assertEquals(WsConnectionState.LIVE, f.ws.state.value)
                assertEquals(nonce, f.httpSends.last().client_nonce)
                assertEquals("FAILED", f.store.transaction { selectMessage(7, nonce).executeAsOne().status })

                f.sync.queue.retryMessage(7, nonce)
                runCurrent()
                assertEquals(2, f.sent.count { it.send_message?.client_nonce == nonce })
                f.emit(ServerFrame(message_ack = MessageAck(0, nonce, 7, 10L + f.httpSends.size, 100)))
                assertEquals("SENT", f.store.transaction { selectMessage(7, nonce).executeAsOne().status })
            }
        }
    }

    @Test
    fun socketRateLimitAllowsRetryWithoutImmediateHttpFallback() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            val nonce = f.sync.queue.sendMessage(7, "draft")
            runCurrent()
            val seq = f.sent.single { it.send_message != null }.seq
            f.emit(ServerFrame(error = ErrorFrame(ErrorCode.ERROR_CODE_RATE_LIMITED, ref_seq = seq)))
            advanceTimeBy(5_001)
            assertEquals("FAILED", f.store.transaction { selectMessage(7, nonce).executeAsOne().status })
            assertTrue(f.httpSends.isEmpty())
        }
    }

    @Test
    fun permanentSocketErrorFailsOnlyItsOwnNonce() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            val nonce = f.sync.queue.sendMessage(7, "draft")
            runCurrent()
            val seq = f.sent.single { it.send_message != null }.seq
            f.emit(ServerFrame(error = ErrorFrame(ErrorCode.ERROR_CODE_FORBIDDEN, ref_seq = seq)))
            assertEquals("FAILED", f.store.transaction { selectMessage(7, nonce).executeAsOne().status })
            assertTrue(f.httpSends.isEmpty())
        }
    }

    @Test
    fun syncReconcilesOfflineNonceBeforeFlush() = runTest {
        Fixture(this).useFixture { f ->
            f.sync.bootstrap()
            f.status = HttpStatusCode.ServiceUnavailable
            val nonce = f.sync.queue.sendMessage(7, "offline")
            runCurrent()
            f.syncPage = { SyncChannelMessages(7, listOf(message(11, nonce))) }
            f.ws.connect()
            runCurrent()
            assertTrue(f.sent.none { it.send_message != null })
            val row = f.store.observeMessages(7).first().single { it.client_nonce == nonce }
            assertEquals("SENT", row.status)
            assertEquals(11L, row.server_id)
        }
    }

    @Test
    fun liveUpdatesPreserveOwnReactionAndExpireTyping() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            f.store.transaction {
                upsertMember(tech.jamshedpur.shared.db.Member(2, 3, "friend", "Friend", null, 0, 1, 0))
            }
            f.emit(ServerFrame(presence = PresenceDelta(3, true)))
            assertEquals(1L, f.store.observeMembers(2).first().single().online)
            f.emit(ServerFrame(typing = TypingBroadcast(7, 3)))
            assertEquals(setOf(3L), f.sync.typingByChannel.value[7])
            f.emit(ServerFrame(message_updated = MessageUpdated(message(10).copy(body = "edit", edited_at_ms = 123))))
            f.emit(ServerFrame(reaction_updated = ReactionUpdated(7, 10, "🔥", 1, 1, true)))
            f.emit(ServerFrame(reaction_updated = ReactionUpdated(7, 10, "🔥", 2, 3, true)))
            val row = f.store.observeMessages(7).first().single()
            assertEquals("edit", row.body)
            assertEquals(ReactionCount("🔥", 2, true), ReactionCount.ADAPTER.unpack(row.reactions_json).single())
            f.emit(ServerFrame(message_deleted = MessageDeleted(7, 10)))
            assertEquals(1L, f.store.observeMessages(7).first().single().deleted)
            advanceTimeBy(6_001)
            assertTrue(f.sync.typingByChannel.value.isEmpty())
        }
    }

    @Test
    fun onlyUnfinishedChannelsContinueAfterFullPage() = runTest {
        Fixture(this).useFixture { f ->
            f.sync.bootstrap()
            f.store.transaction {
                save(Channel(8, 2, "other"))
                advanceSyncCursor(8, 42)
            }
            f.syncPage = { after ->
                if (after == 10L) SyncChannelMessages(7, (11L..110L).map { message(it) }, true)
                else SyncChannelMessages(7, listOf(message(111)))
            }
            f.sync.syncMissed()
            assertEquals(listOf(
                listOf(SyncChannelCursor(7, 10), SyncChannelCursor(8, 42)),
                listOf(SyncChannelCursor(7, 110)),
            ), f.batches)
            assertEquals(102, f.store.observeMessages(7, 150).first().size)
            assertEquals(111L, f.store.observeReadState(7).first()?.last_synced_id)
            assertEquals(42L, f.store.observeReadState(8).first()?.last_synced_id)
        }
    }
}
