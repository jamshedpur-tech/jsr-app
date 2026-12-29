package tech.jamshedpur.shared.repository

import jsr.v1.*
import kotlinx.coroutines.*
import tech.jamshedpur.shared.db.Member
import tech.jamshedpur.shared.network.JsrApiClient
import tech.jamshedpur.shared.sync.*
import tech.jamshedpur.shared.ws.WsSessionManager
import kotlin.time.Clock

/** Login-scoped facade. The host owns the driver, API client and socket manager. */
class JsrRepository(
    private val storage: SyncStorage,
    private val api: JsrApiClient,
    private val ws: WsSessionManager,
    scope: CoroutineScope,
    wallClockMs: () -> Long = { Clock.System.now().toEpochMilliseconds() },
) {
    private val session = SupervisorJob(scope.coroutineContext[Job])
    private val sync = DeltaSyncEngine(storage, api, ws, scope + session)
    private val map = MapPinSync(storage, api, ws, scope + session, wallClockMs)
    private val store = storage.store

    val connectionState = ws.state
    val latencyMs = ws.latencyMs
    val typingByChannel = sync.typingByChannel
    val syncErrors = sync.errors
    val mapSyncErrors = map.errors

    fun observeCommunities() = store.observeCommunities()
    fun observeChannels(communityId: Long) = store.observeChannels(communityId)
    fun observeMessages(channelId: Long, pageSize: Long = 50, offset: Long = 0) =
        store.observeMessages(channelId, pageSize, offset)
    fun observeMembers(communityId: Long) = store.observeMembers(communityId)
    fun observeReadState(channelId: Long) = store.observeReadState(channelId)
    fun observeMapPins() = store.observeMapPins()
    fun observeMapClockSkewMs() = store.observeMapClockSkewMs()

    suspend fun requestOtp(email: String) = api.requestOtp(OtpRequest(email))
    suspend fun verifyOtp(email: String, otp: String, deviceId: String) =
        api.verifyOtp(OtpVerifyRequest(email, otp, deviceId))
    suspend fun authGoogle(idToken: String, deviceId: String) =
        api.authGoogle(GoogleAuthRequest(idToken, deviceId))

    suspend fun bootstrap() {
        sync.bootstrap()
        ws.connect()
    }

    suspend fun syncMissed() = sync.syncMissed()

    suspend fun logout() {
        session.cancelAndJoin()
        ws.disconnect()
        api.logout()
    }

    suspend fun sendMessage(
        channelId: Long,
        body: String,
        replyToId: Long? = null,
        attachments: List<Attachment> = emptyList(),
    ) = sync.queue.sendMessage(channelId, body, replyToId, attachments)

    suspend fun retryMessage(channelId: Long, clientNonce: String) =
        sync.queue.retryMessage(channelId, clientNonce)

    suspend fun toggleReaction(channelId: Long, messageId: Long, emoji: String) {
        storage.react(api.toggleReaction(ToggleReactionRequest(channelId, messageId, emoji)))
    }

    suspend fun deleteMessage(channelId: Long, messageId: Long) {
        api.deleteMessage(DeleteMessageRequest(channelId, messageId))
        store.transaction { softDeleteMessage(channelId, messageId) }
    }

    suspend fun ackRead(channelId: Long, messageId: Long) {
        ws.sendAckRead(channelId, messageId)
        store.transaction { upsertReadState(channelId, messageId, 0) }
    }

    suspend fun discoverCommunities() = api.discoverCommunities().communities

    suspend fun createCommunity(request: CreateCommunityRequest) =
        api.createCommunity(request).also { sync.bootstrap() }

    suspend fun joinCommunity(request: JoinCommunityRequest) =
        api.joinCommunity(request).also { sync.bootstrap() }

    suspend fun createChannel(request: CreateChannelRequest) = api.createChannel(request).also {
        store.transaction { save(it) }
        sync.subscribe()
    }

    suspend fun refreshMembers(communityId: Long) {
        val members = api.getMembers(communityId).members
        store.transaction {
            for (m in members) {
                upsertMember(Member(communityId, m.user_id, m.handle, m.display_name,
                    m.avatar_key.ifEmpty { null }, m.verified_badge.toLong(), m.role_bits, m.online.flag()))
            }
        }
    }

    suspend fun loadOlderHistory(channelId: Long, before: Long, limit: Int = 50): Boolean {
        val page = api.getChannelHistory(channelId, before, limit)
        store.transaction {
            for (item in page.messages) {
                require(item.channel_id == channelId)
                merge(item)
            }
        }
        return page.has_more
    }

    suspend fun updateProfile(request: UpdateProfileRequest) = api.updateProfile(request).also {
        store.transaction { save(it, Clock.System.now().toEpochMilliseconds()) }
    }

    suspend fun createReport(request: CreateReportRequest, mapPinId: Long = 0L) =
        api.createReport(request, mapPinId)

    suspend fun syncMapPins() = map.sync()

    suspend fun purgeExpiredMapPins() = map.purgeExpired()

    suspend fun createMapPin(
        category: MapPinCategory,
        title: String,
        description: String,
        lat: Double,
        lng: Double,
        linkedChannelId: Long = 0L,
        linkedCommunityId: Long = 0L,
        linkedChannelName: String = "",
        startsAtMs: Long = 0L,
        endsAtMs: Long = 0L,
    ) = map.createPin(category, title, description, lat, lng, linkedChannelId, linkedCommunityId,
        linkedChannelName, startsAtMs, endsAtMs)

    suspend fun retryMapPin(localId: Long) = map.retryPin(localId)

    suspend fun voteMapPin(localId: Long, value: Int) = map.vote(localId, value)

    suspend fun deleteMapPin(localId: Long) = map.deletePin(localId)
}
