package tech.jamshedpur.shared.state

import io.ktor.client.engine.mock.*
import io.ktor.http.*
import jsr.v1.*
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.channels.Channel as Pipe
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.test.*
import tech.jamshedpur.shared.db.DatabaseDriverFactory
import tech.jamshedpur.shared.db.JsrDatabase
import tech.jamshedpur.shared.db.JsrLocalStore
import tech.jamshedpur.shared.db.SyncMetaKeys
import tech.jamshedpur.shared.network.*
import tech.jamshedpur.shared.repository.JsrRepository
import tech.jamshedpur.shared.sync.SyncStorage
import tech.jamshedpur.shared.sync.save
import tech.jamshedpur.shared.sync.upsertMapPin
import tech.jamshedpur.shared.ws.*
import kotlin.test.*

@OptIn(ExperimentalCoroutinesApi::class)
class MapRadarStoreTest {
    private companion object {
        const val BASE = 1_800_000_000_000L
        const val DAY = 24 * 60 * 60 * 1000L
    }

    private inline fun Fixture.useFixture(block: (Fixture) -> Unit) {
        try { block(this) } finally { dispose() }
    }

    private class Fixture(val test: TestScope) : WsTransport.Connection {
        val dispatcher = StandardTestDispatcher(test.testScheduler)
        val driver = DatabaseDriverFactory().createDriver()
        // Platforms without an in-memory default reuse a file. Start every test from an empty cache.
        val database = JsrDatabase(driver).also { it.jsrQueries.clearAll() }
        val store = JsrLocalStore(database, dispatcher)
        val storage = SyncStorage(driver, store)
        val tokens = InMemoryTokenStorage(StoredTokens("token", "refresh", 0, "device"))
        val log = mutableListOf<String>()
        val sent = mutableListOf<ClientFrame>()
        val incoming = Pipe<ServerFrame>(Pipe.UNLIMITED)
        val creates = mutableListOf<CreateMapPinRequest>()
        val votes = mutableListOf<VoteMapPinRequest>()
        val reports = mutableListOf<CreateReportRequest>()
        var page: (Long) -> ListMapPinsResponse = { ListMapPinsResponse(full_snapshot = true, server_time_ms = wallNow()) }
        var createStatus = HttpStatusCode.OK
        var voteStatus = HttpStatusCode.OK
        var voteGate: CompletableDeferred<Unit>? = null
        var voteReply: (Long, Int) -> VoteMapPinResponse = { id, value -> VoteMapPinResponse(pin(id, version = 2), my_vote = value) }
        /** Holds subscribe_map frames inside the socket write until completed. */
        var subscribeMapGate: CompletableDeferred<Unit>? = null
        val engine = MockEngine.create {
            dispatcher = this@Fixture.dispatcher
            addHandler { req ->
                val path = req.url.encodedPath
                val vote = Regex("/v1/map/pins/(\\d+)/vote").matchEntire(path)
                val single = Regex("/v1/map/pins/(\\d+)").matchEntire(path)
                when {
                    path == "/v1/map/pins" && req.method == HttpMethod.Get -> {
                        val since = checkNotNull(req.url.parameters["since"]).toLong()
                        log += "GET since=$since"
                        respond(page(since).encode())
                    }
                    path == "/v1/map/pins" && req.method == HttpMethod.Post -> {
                        val request = CreateMapPinRequest.ADAPTER.decode(req.body.toByteArray())
                        creates += request
                        if (createStatus != HttpStatusCode.OK) respond("", createStatus)
                        else respond(pin(110).copy(title = request.title, lat = request.lat, lng = request.lng,
                            author_id = 1, category = request.category).encode())
                    }
                    vote != null -> {
                        val request = VoteMapPinRequest.ADAPTER.decode(req.body.toByteArray())
                        assertEquals(vote.groupValues[1].toLong(), request.pin_id)
                        votes += request
                        voteGate?.await()
                        if (voteStatus != HttpStatusCode.OK) respond("", voteStatus)
                        else respond(voteReply(request.pin_id, request.value_).encode())
                    }
                    single != null && req.method == HttpMethod.Delete -> respond("")
                    path == "/v1/reports" -> {
                        reports += CreateReportRequest.ADAPTER.decode(req.body.toByteArray())
                        respond(ReportResponse(1).encode())
                    }
                    path == "/v1/sync" -> respond(SyncResponse().encode())
                    else -> fail(req.url.toString())
                }
            }
        }
        val api = JsrApiClient("https://example.test", tokens, engine)
        val ws = WsSessionManager(test.backgroundScope, WsTransport { this }, tokens, { 0 }, { test.currentTime })
        val visible = MutableStateFlow(true)
        val repo = JsrRepository(storage, api, ws, test.backgroundScope, wallClockMs = ::wallNow)
        val radar = MapRadarStore(repo, ws, test.backgroundScope, visible, ::wallNow)

        fun wallNow() = BASE + test.currentTime

        fun pin(
            id: Long,
            version: Long = 1,
            category: MapPinCategory = MapPinCategory.MAP_PIN_CATEGORY_TRAFFIC_ADVISORY,
            expiresAtMs: Long = 0,
            permanent: Boolean = false,
            confirm: Int = 0,
            clear: Int = 0,
            myVote: Int = 0,
        ) = MapPin(id = id, category = category, title = "Pin $id", lat = 22.804612, lng = 86.203512,
            author_id = 2, author_handle = "ravi", expires_at_ms = expiresAtMs, permanent = permanent,
            confirm_count = confirm, clear_count = clear, my_vote = myVote, created_at_ms = BASE,
            updated_at_ms = BASE, version = version)

        suspend fun seed(vararg rows: MapPin) = store.transaction { rows.forEach { upsertMapPin(it, it.my_vote) } }

        val pins get() = radar.state.value.pins

        suspend fun row(nonce: String) = store.transaction { selectMapPinByNonce(nonce).executeAsOneOrNull() }
        val ids get() = pins.map { it.serverId }

        override suspend fun send(frame: ClientFrame) {
            if (frame.subscribe_map != null) subscribeMapGate?.await()
            sent += frame
            if (frame.subscribe_map != null) log += "subscribe_map"
            if (frame.unsubscribe_map != null) log += "unsubscribe_map"
            if (frame.auth != null) incoming.send(ServerFrame(auth_ok = AuthOk(1)))
        }
        override suspend fun receive() = incoming.receive()
        override suspend fun close() = Unit

        suspend fun live() {
            ws.connect()
            test.runCurrent()
            assertEquals(WsConnectionState.LIVE, ws.state.value)
        }

        fun emit(frame: ServerFrame) {
            incoming.trySend(frame).getOrThrow()
            test.runCurrent()
        }

        fun dispose() {
            api.close()
            engine.close()
            driver.close()
        }
    }

    @Test
    fun cachedPinsEmitBeforeAnyNetwork() = runTest {
        Fixture(this).useFixture { f ->
            f.seed(f.pin(50), f.pin(51, category = MapPinCategory.MAP_PIN_CATEGORY_EVENT,
                expiresAtMs = f.wallNow() + DAY))
            runCurrent()
            assertEquals(listOf(50L, 51L), f.ids)

            f.radar.enter()
            runCurrent()
            val open = f.radar.state.value
            assertTrue(open.isOpen)
            assertEquals(listOf(50L, 51L), f.ids)
            assertEquals(1, open.counts[MapPinCategory.MAP_PIN_CATEGORY_EVENT])
            assertEquals(22.804612, f.pins.first().lat)

            f.radar.setFilter(MapPinCategory.MAP_PIN_CATEGORY_EVENT)
            runCurrent()
            assertEquals(listOf(51L), f.ids)
            f.radar.selectPin(f.pins.single().localId)
            runCurrent()
            assertEquals(51L, f.radar.state.value.selectedPin?.serverId)

            // Offline: the subscription is recorded, but nothing reaches the network.
            assertTrue(f.log.isEmpty())
            assertTrue(f.sent.isEmpty())
        }
    }

    @Test
    fun subscribesBeforeGetResubscribesOnReconnectAndUnsubscribesAfterGrace() = runTest {
        Fixture(this).useFixture { f ->
            val cursor = BASE - 30_000
            f.page = { since ->
                if (since == 0L) ListMapPinsResponse(listOf(f.pin(50), f.pin(51)), next_since_ms = cursor,
                    full_snapshot = true, server_time_ms = f.wallNow())
                else ListMapPinsResponse(removed = listOf(MapPinRemoval(51,
                    MapPinRemovalReason.MAP_PIN_REMOVAL_REASON_AUTHOR, 2)),
                    next_since_ms = cursor + 1_000, server_time_ms = f.wallNow())
            }
            f.live()
            f.radar.enter()
            runCurrent()
            assertEquals(listOf("subscribe_map", "GET since=0"), f.log)
            assertEquals("jsr", f.sent.mapNotNull { it.subscribe_map }.single().region)
            assertEquals(listOf(50L, 51L), f.ids)
            assertEquals(cursor, f.store.syncMeta(SyncMetaKeys.MAP_NEXT_SINCE_MS))
            assertEquals(0L, f.store.syncMeta(SyncMetaKeys.MAP_CLOCK_SKEW_MS))

            f.emit(ServerFrame(force_resync = ForceResync("test")))
            advanceTimeBy(1_001)
            runCurrent()
            assertEquals(WsConnectionState.LIVE, f.ws.state.value)
            assertEquals(2, f.log.count { it == "subscribe_map" })
            assertTrue(f.log.lastIndexOf("subscribe_map") < f.log.indexOf("GET since=$cursor"), f.log.toString())
            assertEquals(listOf(50L), f.ids)
            assertEquals(cursor + 1_000, f.store.syncMeta(SyncMetaKeys.MAP_NEXT_SINCE_MS))

            f.radar.exit()
            advanceTimeBy(999)
            runCurrent()
            assertFalse("unsubscribe_map" in f.log)
            advanceTimeBy(2)
            runCurrent()
            assertEquals("unsubscribe_map", f.log.last())
        }
    }

    @Test
    fun permanentPinsNeverExpire() = runTest {
        Fixture(this).useFixture { f ->
            val toll = MapPinCategory.MAP_PIN_CATEGORY_TOLL_INFRA
            // 61 carries a stray past expiry. permanent wins.
            f.seed(f.pin(60, category = toll, permanent = true),
                f.pin(61, category = toll, permanent = true, expiresAtMs = f.wallNow() - 1))
            f.radar.enter()
            runCurrent()
            assertEquals(listOf(60L, 61L), f.ids)

            advanceTimeBy(30 * DAY)
            runCurrent()
            f.repo.purgeExpiredMapPins()
            runCurrent()
            assertEquals(listOf(60L, 61L), f.ids)
            assertTrue(f.pins.all { it.permanent && it.expiresAtMs == 0L })
        }
    }

    @Test
    fun timedPinsExpireOfflineOnOneTimer() = runTest {
        Fixture(this).useFixture { f ->
            val expiry = f.wallNow() + 60_000
            f.seed(f.pin(70, expiresAtMs = expiry), f.pin(71, expiresAtMs = expiry + 60_000), f.pin(72))
            runCurrent()
            assertEquals(listOf(70L, 71L, 72L), f.ids)

            advanceTimeBy(59_999)
            runCurrent()
            assertEquals(listOf(70L, 71L, 72L), f.ids)
            advanceTimeBy(1)
            runCurrent()
            assertEquals(listOf(71L, 72L), f.ids)
            advanceTimeBy(60_000)
            runCurrent()
            // 72 has no expiry and stays.
            assertEquals(listOf(72L), f.ids)
            assertEquals(WsConnectionState.DISCONNECTED, f.ws.state.value)
            assertTrue(f.log.isEmpty())
        }
    }

    @Test
    fun optimisticVoteRollsBackOnFailure() = runTest {
        Fixture(this).useFixture { f ->
            f.seed(f.pin(80, confirm = 2, clear = 1))
            runCurrent()
            val local = f.pins.single().localId

            f.voteGate = CompletableDeferred()
            f.voteStatus = HttpStatusCode.ServiceUnavailable
            f.radar.vote(local, 1)
            runCurrent()
            with(f.pins.single()) {
                assertEquals(1L, myVote)
                assertEquals(3L, confirmCount)
                assertEquals(1L, clearCount)
                assertTrue(votePending)
            }
            f.voteGate?.complete(Unit)
            runCurrent()
            with(f.pins.single()) {
                assertEquals(0L, myVote)
                assertEquals(2L, confirmCount)
                assertFalse(votePending)
            }
            assertNotNull(f.radar.state.value.error)

            f.voteGate = null
            f.voteStatus = HttpStatusCode.OK
            f.voteReply = { id, value -> VoteMapPinResponse(f.pin(id, version = 2, confirm = 2, clear = 2), my_vote = value) }
            f.radar.vote(local, -1)
            runCurrent()
            with(f.pins.single()) {
                assertEquals(-1L, myVote)
                assertEquals(2L, confirmCount)
                assertEquals(2L, clearCount)
                assertFalse(votePending)
            }
            assertNull(f.radar.state.value.error)
            assertEquals(listOf(1, -1), f.votes.map { it.value_ })

            f.radar.reportPin(local, ReportReason.REPORT_REASON_SPAM, "fake")
            runCurrent()
            val report = f.reports.single()
            assertEquals(80L, report.map_pin_id)
            assertEquals(2L, report.target_user_id)
        }
    }

    @Test
    fun tombstonesAreVersionGuardedAndLiveFramesKeepMyVote() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            f.seed(f.pin(90, version = 3), f.pin(91, version = 1, myVote = 1, confirm = 4))
            runCurrent()
            val author = MapPinRemovalReason.MAP_PIN_REMOVAL_REASON_AUTHOR
            f.emit(ServerFrame(map_delta = MapPinDelta(removed = listOf(MapPinRemoval(90, author, 2)))))
            assertEquals(listOf(90L, 91L), f.ids)
            f.emit(ServerFrame(map_delta = MapPinDelta(removed = listOf(MapPinRemoval(90, author, 4)))))
            assertEquals(listOf(91L), f.ids)
            // A replayed upsert at the tombstone's version cannot resurrect it.
            f.emit(ServerFrame(map_delta = MapPinDelta(upserted = listOf(f.pin(90, version = 4)))))
            assertEquals(listOf(91L), f.ids)

            // Broadcasts send my_vote = 0. The local vote survives.
            f.emit(ServerFrame(map_delta = MapPinDelta(upserted = listOf(f.pin(91, version = 2, confirm = 5)))))
            with(f.pins.single()) {
                assertEquals(1L, myVote)
                assertEquals(5L, confirmCount)
            }
        }
    }

    @Test
    fun offlineCreateStaysPendingThenPublishesOnLive() = runTest {
        Fixture(this).useFixture { f ->
            f.store.transaction { save(UserProfile(1, "me", "Me"), 0) }
            f.createStatus = HttpStatusCode.ServiceUnavailable
            f.radar.createPin(MapPinCategory.MAP_PIN_CATEGORY_TRAFFIC_ADVISORY, "Jam at Sakchi", "", 22.804612, 86.203512)
            runCurrent()
            val pending = f.pins.single()
            assertTrue(pending.isPending)
            assertNull(pending.serverId)
            assertEquals(22_804_612L, pending.latE6)
            assertEquals(1, f.creates.size)

            f.createStatus = HttpStatusCode.OK
            f.live()
            val published = f.pins.single()
            assertEquals(pending.localId, published.localId)
            assertEquals(110L, published.serverId)
            assertFalse(published.isPending)
            assertEquals(2, f.creates.size)
            assertEquals(f.creates[0].client_nonce, f.creates[1].client_nonce)
            assertEquals(22.804612, f.creates[1].lat)
        }
    }

    @Test
    fun clearAllEmptiesMapPinAndSyncMeta() = runTest {
        Fixture(this).useFixture { f ->
            f.seed(f.pin(100), f.pin(101))
            f.store.transaction {
                removeServerPin(version = 2, removedAtMs = BASE, serverId = 101)
                putSyncMeta(SyncMetaKeys.MAP_NEXT_SINCE_MS, 5)
                putSyncMeta(SyncMetaKeys.MAP_CLOCK_SKEW_MS, 7)
            }
            runCurrent()
            assertEquals(listOf(100L), f.ids)

            f.store.transaction { clearAll() }
            runCurrent()
            assertTrue(f.pins.isEmpty())
            f.store.transaction {
                assertTrue(selectSnapshotCandidates(Long.MAX_VALUE).executeAsList().isEmpty())
                assertTrue(selectPendingPins().executeAsList().isEmpty())
                assertNull(selectSyncMeta(SyncMetaKeys.MAP_NEXT_SINCE_MS).executeAsOneOrNull())
                assertNull(selectSyncMeta(SyncMetaKeys.MAP_CLOCK_SKEW_MS).executeAsOneOrNull())
            }
        }
    }

    @Test
    fun removalOfUnknownPinLeavesTombstoneThatBlocksDelayedUpserts() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            f.seed(f.pin(121, category = MapPinCategory.MAP_PIN_CATEGORY_TOLL_INFRA, permanent = true))
            runCurrent()
            val author = MapPinRemovalReason.MAP_PIN_REMOVAL_REASON_AUTHOR
            // The removal overtakes the pin's own upserts.
            f.emit(ServerFrame(map_delta = MapPinDelta(removed = listOf(MapPinRemoval(120, author, 5)))))
            val tombstone = assertNotNull(f.row("removed-120"))
            assertEquals(120L, tombstone.server_id)
            assertEquals("REMOVED", tombstone.status)
            assertEquals(5L, tombstone.version)
            assertEquals(f.wallNow(), tombstone.updated_at_ms)
            assertEquals(f.wallNow(), tombstone.expires_at_ms)
            assertEquals(listOf(121L), f.ids)

            f.emit(ServerFrame(map_delta = MapPinDelta(upserted = listOf(f.pin(120, version = 4)))))
            f.emit(ServerFrame(map_delta = MapPinDelta(upserted = listOf(f.pin(120, version = 5)))))
            assertEquals(listOf(121L), f.ids)

            // A snapshot without the pin keeps the tombstone, so a later stale frame still cannot add it.
            f.page = { ListMapPinsResponse(listOf(f.pin(121, category = MapPinCategory.MAP_PIN_CATEGORY_TOLL_INFRA,
                permanent = true)), full_snapshot = true, server_time_ms = f.wallNow()) }
            f.repo.syncMapPins()
            runCurrent()
            assertNotNull(f.row("removed-120"))
            f.emit(ServerFrame(map_delta = MapPinDelta(upserted = listOf(f.pin(120, version = 3)))))
            assertEquals(listOf(121L), f.ids)

            // The same holds for removals that come in an HTTP page.
            f.page = { ListMapPinsResponse(removed = listOf(MapPinRemoval(130, author, 2)),
                next_since_ms = BASE, server_time_ms = f.wallNow()) }
            f.repo.syncMapPins()
            runCurrent()
            assertEquals("REMOVED", f.row("removed-130")?.status)
            f.emit(ServerFrame(map_delta = MapPinDelta(upserted = listOf(f.pin(130, version = 2)))))
            assertEquals(listOf(121L), f.ids)

            // A genuinely newer version is a re-publish and replaces the tombstone.
            f.emit(ServerFrame(map_delta = MapPinDelta(upserted = listOf(f.pin(120, version = 6)))))
            assertEquals(setOf(120L, 121L), f.ids.toSet())
            assertEquals("SENT", f.row("removed-120")?.status)

            // Old tombstones are purged. The live permanent pin stays.
            advanceTimeBy(60 * 60 * 1000L + 1)
            runCurrent()
            f.repo.purgeExpiredMapPins()
            runCurrent()
            assertNull(f.row("removed-130"))
            assertEquals(setOf(120L, 121L), f.ids.toSet())
            assertTrue(f.pins.single { it.serverId == 121L }.permanent)
        }
    }

    @Test
    fun voteReplyOlderThanLiveFrameStillReconcilesMyVote() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            f.seed(f.pin(140, version = 1, confirm = 2))
            runCurrent()
            val local = f.pins.single().localId

            f.voteGate = CompletableDeferred()
            f.voteReply = { id, value -> VoteMapPinResponse(f.pin(id, version = 2, confirm = 3), my_vote = value) }
            f.radar.vote(local, 1)
            runCurrent()
            assertEquals(1, f.votes.single().value_)
            assertEquals(140L, f.votes.single().pin_id)
            assertTrue(f.pins.single().votePending)

            // The vote's broadcast and a later change land before the HTTP reply.
            f.emit(ServerFrame(map_delta = MapPinDelta(upserted = listOf(f.pin(140, version = 3, confirm = 3, clear = 1)))))
            with(f.pins.single()) {
                assertEquals(1L, myVote)
                assertTrue(votePending)
            }

            f.voteGate?.complete(Unit)
            runCurrent()
            with(f.pins.single()) {
                assertEquals(1L, myVote)
                assertFalse(votePending)
                // Version 3 stays. The older reply pin is skipped.
                assertEquals(3L, confirmCount)
                assertEquals(1L, clearCount)
            }
            assertEquals(3L, f.row("server-140")?.version)
            assertEquals(1L, f.row("server-140")?.my_vote)
            assertNull(f.radar.state.value.error)
        }
    }

    @Test
    fun subscribeMapReturnsOnlyAfterFrameIsWritten() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            f.subscribeMapGate = CompletableDeferred()
            var returned = false
            launch {
                f.ws.subscribeMap()
                returned = true
            }
            f.radar.enter()
            runCurrent()
            // The frame is queued but the socket write has not finished: no return and no GET yet.
            assertFalse(returned)
            assertTrue(f.log.isEmpty(), f.log.toString())

            f.subscribeMapGate?.complete(Unit)
            runCurrent()
            assertTrue(returned)
            assertEquals(listOf("subscribe_map", "GET since=0"), f.log)
            assertEquals(1, f.sent.count { it.subscribe_map != null })
        }
    }

    @Test
    fun subscribeMapSurvivesSocketLossAndReconnectFlushesBeforeLive() = runTest {
        Fixture(this).useFixture { f ->
            f.live()
            f.subscribeMapGate = CompletableDeferred()
            f.radar.enter()
            runCurrent()
            assertTrue(f.log.isEmpty())

            // The socket dies with the frame unwritten. subscribeMap returns, but nothing syncs offline.
            f.emit(ServerFrame(force_resync = ForceResync("test")))
            assertEquals(WsConnectionState.BACKOFF, f.ws.state.value)
            assertTrue(f.log.isEmpty(), f.log.toString())

            // The next session re-sends the frame and holds LIVE until it is written.
            advanceTimeBy(1_001)
            runCurrent()
            assertEquals(WsConnectionState.AUTHENTICATING, f.ws.state.value)
            assertTrue(f.log.isEmpty(), f.log.toString())

            f.subscribeMapGate?.complete(Unit)
            runCurrent()
            assertEquals(WsConnectionState.LIVE, f.ws.state.value)
            assertEquals(listOf("subscribe_map", "GET since=0"), f.log)
        }
    }
}
