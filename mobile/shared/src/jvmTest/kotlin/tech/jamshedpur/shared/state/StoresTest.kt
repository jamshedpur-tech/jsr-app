package tech.jamshedpur.shared.state

import app.cash.turbine.test
import io.ktor.client.engine.mock.*
import io.ktor.http.HttpStatusCode
import jsr.v1.*
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.channels.Channel as Pipe
import kotlinx.coroutines.test.*
import tech.jamshedpur.shared.db.DatabaseDriverFactory
import tech.jamshedpur.shared.network.*
import tech.jamshedpur.shared.sync.save
import tech.jamshedpur.shared.ws.*
import kotlin.test.*

@OptIn(ExperimentalCoroutinesApi::class)
class StoresTest {
    private class Fixture(val test: TestScope, signedIn: Boolean, offline: Boolean) : WsTransport.Connection {
        val cacheReady = CompletableDeferred<Unit>().apply { if (!offline) complete(Unit) }
        private val backing = InMemoryTokenStorage(if (signedIn) StoredTokens("access", "refresh", 0, "device") else null)
        val tokens = object : TokenStorage by backing {
            override suspend fun read(): StoredTokens? {
                cacheReady.await()
                return backing.read()
            }
        }
        val user = UserProfile(1, "u_1", "Sam", email = "sam@example.test")
        val incoming = Pipe<ServerFrame>(Pipe.UNLIMITED)
        val sent = mutableListOf<ClientFrame>()
        private val dispatcher = StandardTestDispatcher(test.testScheduler)
        private val engine = MockEngine.create {
            dispatcher = this@Fixture.dispatcher
            addHandler { req ->
                when (req.url.encodedPath) {
                    "/v1/auth/otp/request" -> respond(OtpRequestResponse(dev_otp_hint = "123456").encode())
                    "/v1/auth/otp/verify" -> {
                        assertEquals("123456", OtpVerifyRequest.ADAPTER.decode(req.body.toByteArray()).otp)
                        respond(AuthTokens("access", "refresh", user = user).encode())
                    }
                    "/v1/auth/google" -> {
                        assertEquals("dev:sam@example.test:Sam", GoogleAuthRequest.ADAPTER.decode(req.body.toByteArray()).id_token)
                        respond(AuthTokens("access", "refresh", user = user).encode())
                    }
                    "/v1/auth/logout" -> respond("")
                    "/v1/me" -> {
                        val change = UpdateProfileRequest.ADAPTER.decode(req.body.toByteArray())
                        respond(user.copy(handle = change.handle!!, display_name = change.display_name!!).encode())
                    }
                    "/v1/bootstrap" -> if (offline) respond("", HttpStatusCode.ServiceUnavailable)
                        else respond(BootstrapResponse(user,
                            listOf(Community(2, "city", "City"), Community(3, "park", "Park")),
                            listOf(Channel(7, 2, "general", slowmode_sec = 2), Channel(8, 2, "local"),
                                Channel(9, 3, "events"))).encode())
                    "/v1/communities/discover" -> respond(DiscoverCommunitiesResponse(listOf(
                        Community(2, "city", "City", category = "Local"),
                        Community(3, "park", "Park", category = "Nature"),
                    )).encode())
                    "/v1/communities/join" -> {
                        val target = JoinCommunityRequest.ADAPTER.decode(req.body.toByteArray())
                        assertEquals(3L, target.community_id)
                        respond(Community(3, "park", "Park").encode())
                    }
                    "/v1/sync" -> respond(SyncResponse().encode())
                    "/v1/communities/2/members", "/v1/communities/3/members" -> respond(MembersResponse().encode())
                    "/v1/channels/7/history", "/v1/channels/8/history", "/v1/channels/9/history" -> {
                        val id = req.url.segments.dropLast(1).last().toLong()
                        respond(HistoryResponse(listOf(Message(id * 10, id, 2, body = "hello"))).encode())
                    }
                    else -> fail(req.url.toString())
                }
            }
        }
        val app = JsrAppContainer(DatabaseDriverFactory(), tokens, dispatcher = dispatcher,
            engine = engine, transport = WsTransport { this }, timeSource = test.testScheduler.timeSource)

        override suspend fun send(frame: ClientFrame) {
            sent += frame
            if (frame.auth != null) incoming.send(ServerFrame(auth_ok = AuthOk(1)))
        }
        override suspend fun receive() = incoming.receive()
        override suspend fun close() = Unit

        fun dispose() {
            app.close()
            test.runCurrent()
            engine.close()
        }
    }

    private fun stores(signedIn: Boolean = true, offline: Boolean = false, block: suspend Fixture.() -> Unit) =
        runTest {
            val fixture = Fixture(this, signedIn, offline)
            try { fixture.block() } finally { fixture.dispose() }
        }

    @Test fun otpOnboardingLogoutAndNewSession() = stores(signedIn = false) {
        val auth = app.authStore
        auth.state.test {
            assertTrue(awaitItem().isLoading)
            test.runCurrent()
            assertEquals(AuthStoreState(), awaitItem())
            auth.requestOtp(user.email)
            test.runCurrent()
            assertTrue(awaitItem().isLoading)
            val requested = expectMostRecentItem()
            assertTrue(requested.otpSent)
            assertEquals("123456", requested.devOtpHint)
            auth.verifyOtp(user.email, "123456")
            test.runCurrent()
            val login = expectMostRecentItem()
            assertTrue(login.isAuthenticated && login.needsOnboarding)
            assertNull(login.devOtpHint)
            auth.completeOnboarding("Sam", "sam")
            test.runCurrent()
            assertFalse(expectMostRecentItem().needsOnboarding)
            assertEquals("sam", app.profileStore.state.value.user?.handle)
            app.profileStore.logout()
            test.runCurrent()
            assertEquals(AuthStoreState(), expectMostRecentItem())
            assertNull(tokens.read())
            assertTrue(app.workspaceStore.state.value.communities.isEmpty())
            auth.devQuickSignIn(user.email, "Sam")
            test.runCurrent()
            assertTrue(expectMostRecentItem().isAuthenticated)
            assertEquals(WsConnectionState.LIVE, app.ws.state.value)
        }
    }

    @Test fun offlineRestoreKeepsCachedIdentity() = stores(offline = true) {
        app.localStore.transaction { save(user, 1) }
        cacheReady.complete(Unit)
        app.authStore.state.test {
            test.runCurrent()
            val restored = expectMostRecentItem()
            assertTrue(restored.isAuthenticated)
            assertEquals(user, restored.currentUser)
            assertNotNull(restored.errorMessage)
            app.authStore.clearError()
            assertNull(awaitItem().errorMessage)
        }
    }

    @Test fun workspaceSwitchesQueriesAndAcknowledgesSelection() = stores {
        val workspace = app.workspaceStore
        workspace.state.test {
            assertNull(awaitItem().selectedCommunityId)
            test.runCurrent()
            assertEquals(7L, expectMostRecentItem().selectedChannelId)
            sent.clear()
            workspace.selectChannel(8)
            test.runCurrent()
            assertEquals(8L, expectMostRecentItem().selectedChannelId)
            assertEquals(listOf(7L, 8L, 9L), sent.single { it.subscribe != null }.subscribe?.channel_ids)
            assertEquals(AckReadRequest(8, 80), sent.single { it.ack_read != null }.ack_read)
            workspace.selectCommunity(3)
            test.runCurrent()
            val next = expectMostRecentItem()
            assertEquals(3L, next.selectedCommunityId)
            assertEquals(9L, next.channels.single().id)
            assertEquals(9L, next.selectedChannelId)
            assertEquals(WsConnectionState.LIVE, next.connectionState)
        }
    }

    @Test fun optimisticSendTypingSlowmodeAndChannelIsolation() = stores {
        val chat = app.chatStore
        chat.state.test {
            test.runCurrent()
            assertEquals(70L, expectMostRecentItem().messages.single().server_id)
            incoming.send(ServerFrame(typing = TypingBroadcast(7, 2)))
            test.runCurrent()
            assertEquals(setOf(2L), awaitItem().typingUsers)
            chat.onComposerChange("h")
            chat.onComposerChange("hi")
            chat.setReplyTarget(70)
            assertEquals("hi", expectMostRecentItem().composerText)
            chat.sendCurrentMessage()
            test.runCurrent()
            val pending = expectMostRecentItem()
            assertEquals(1, sent.count { it.typing != null })
            assertEquals("hi", pending.messages.first().body)
            assertEquals("PENDING", pending.messages.first().status)
            assertEquals(70L, pending.messages.first().reply_to_id)
            assertNull(pending.replyingToMessageId)
            assertEquals("", pending.composerText)
            assertEquals(2, pending.slowmodeRemainingSec)
            test.advanceTimeBy(1_000)
            test.runCurrent()
            assertEquals(1, awaitItem().slowmodeRemainingSec)
            chat.onComposerChange("private")
            chat.setReplyTarget(70)
            app.workspaceStore.selectChannel(8)
            test.runCurrent()
            val switched = expectMostRecentItem()
            assertEquals(80L, switched.messages.single().server_id)
            assertTrue(switched.typingUsers.isEmpty())
            assertEquals("", switched.composerText)
            assertNull(switched.replyingToMessageId)
            assertEquals(0, switched.slowmodeRemainingSec)
        }
    }

    @Test fun discoveryFiltersAndJoinsBySlug() = stores {
        test.runCurrent()
        val discover = app.discoverStore
        discover.state.test {
            assertTrue(awaitItem().results.isEmpty())
            discover.search("ARK", "nature")
            assertTrue(awaitItem().isLoading)
            test.runCurrent()
            assertEquals(3L, awaitItem().results.single().id)
            discover.join("park")
            assertEquals(setOf(3L), awaitItem().joiningIds)
            test.runCurrent()
            val joined = awaitItem()
            assertNull(joined.error)
            assertTrue(joined.joiningIds.isEmpty())
            assertEquals(3L, app.workspaceStore.state.value.selectedCommunityId)
        }
    }

    @Test fun profileSharesUserAndFollowsSocketLifecycle() = stores {
        test.runCurrent()
        val profile = app.profileStore
        profile.state.test {
            assertEquals(user, awaitItem().user)
            profile.toggleMuteCommunity(2)
            test.runCurrent()
            assertEquals(setOf(2L), awaitItem().mutedCommunityIds)
            profile.updateProfile("Sam", "sam", "avatars/1/sam.webp")
            test.runCurrent()
            val saved = expectMostRecentItem()
            assertEquals("sam", saved.user?.handle)
            assertEquals(saved.user, app.authStore.state.value.currentUser)
            assertNotNull(saved.savedNotice)
            app.onAppBackgrounded()
            test.runCurrent()
            assertEquals(WsConnectionState.DRAINING, awaitItem().connectionState)
            test.advanceTimeBy(5_000)
            test.runCurrent()
            assertEquals(WsConnectionState.DISCONNECTED, expectMostRecentItem().connectionState)
            app.onAppForegrounded()
            test.runCurrent()
            assertEquals(WsConnectionState.LIVE, expectMostRecentItem().connectionState)
        }
    }
}
