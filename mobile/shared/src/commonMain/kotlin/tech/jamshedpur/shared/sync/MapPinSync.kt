package tech.jamshedpur.shared.sync

import jsr.v1.*
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import tech.jamshedpur.shared.db.JsrQueries
import tech.jamshedpur.shared.db.Map_pin
import tech.jamshedpur.shared.db.SyncMetaKeys
import tech.jamshedpur.shared.network.ApiException
import tech.jamshedpur.shared.network.JsrApiClient
import tech.jamshedpur.shared.ws.WsConnectionState
import tech.jamshedpur.shared.ws.WsSessionManager
import kotlin.math.roundToLong
import kotlin.time.Clock
import kotlin.uuid.Uuid

internal object MapPinStatus {
    const val PENDING = "PENDING"
    const val SENT = "SENT"
    const val FAILED = "FAILED"
}

/** Microdegrees, so stored coordinates never drift through REAL. */
internal fun Double.toE6(): Long = (this * 1e6).roundToLong()

/** Applies a server pin. Pass [myVote] only from viewer-specific HTTP replies; live frames pass null. */
internal fun JsrQueries.upsertMapPin(pin: MapPin, myVote: Int?) {
    with(pin) {
        upsertServerPin(
            category = category.value.toLong(),
            title = title,
            description = description,
            latE6 = lat.toE6(),
            lngE6 = lng.toE6(),
            authorId = author_id,
            authorHandle = author_handle,
            authorDisplayName = author_display_name,
            authorAvatarKey = author_avatar_key.ifEmpty { null },
            authorVerifiedBadge = author_verified_badge.toUInt().toLong(),
            linkedChannelId = linked_channel_id.takeIf { it != 0L },
            linkedCommunityId = linked_community_id.takeIf { it != 0L },
            linkedChannelName = linked_channel_name.ifEmpty { null },
            startsAtMs = starts_at_ms,
            // Permanent pins carry expires_at_ms = 0 in the proto. Force it so they can never expire locally.
            expiresAtMs = if (permanent) 0L else expires_at_ms,
            permanent = permanent.flag(),
            confirmCount = confirm_count.toUInt().toLong(),
            clearCount = clear_count.toUInt().toLong(),
            createdAtMs = created_at_ms,
            updatedAtMs = updated_at_ms,
            version = version,
            serverId = id,
        )
    }
    if (myVote != null) setServerVoteAtVersion(myVote = myVote.toLong(), serverId = pin.id, version = pin.version)
}

internal fun JsrQueries.removeMapPin(removal: MapPinRemoval, removedAtMs: Long) {
    removeServerPin(version = removal.version, removedAtMs = removedAtMs, serverId = removal.pin_id)
}

/**
 * Radar pin sync for one login. Live map_delta frames and HTTP pages share one version guard,
 * so duplicate and out-of-order delivery is harmless. The database is the durable queue for
 * unpublished pins, including after process death.
 */
class MapPinSync(
    private val storage: SyncStorage,
    private val api: JsrApiClient,
    private val ws: WsSessionManager,
    private val scope: CoroutineScope,
    private val nowMs: () -> Long = { Clock.System.now().toEpochMilliseconds() },
) {
    private val store = storage.store
    private val syncLock = Mutex()
    private val sendLock = Mutex()
    private val sending = mutableSetOf<String>()
    private val failures = MutableSharedFlow<Exception>(extraBufferCapacity = 8)
    /** Failures of background work: live frames, retries and pending flushes. */
    val errors = failures.asSharedFlow()

    init {
        scope.launch(start = CoroutineStart.UNDISPATCHED) {
            ws.events.collect { frame -> frame.map_delta?.let { background { applyDelta(it) } } }
        }
        scope.launch(start = CoroutineStart.UNDISPATCHED) {
            ws.state.filter { it == WsConnectionState.LIVE }.conflate().collect { background { flushPending() } }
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

    private fun JsrQueries.serverNow() =
        nowMs() + (selectSyncMeta(SyncMetaKeys.MAP_CLOCK_SKEW_MS).executeAsOneOrNull() ?: 0L)

    /** Live frames never advance the cursor. They carry no viewer vote, so the local my_vote stays. */
    internal suspend fun applyDelta(delta: MapPinDelta) {
        if (delta.upserted.isEmpty() && delta.removed.isEmpty()) return
        store.transaction {
            delta.upserted.forEach { upsertMapPin(it, myVote = null) }
            val now = serverNow()
            delta.removed.forEach { removeMapPin(it, now) }
        }
    }

    /** One page per call. The caller subscribes first, so nothing falls between the GET and live frames. */
    suspend fun sync() {
        syncLock.withLock { syncPage() }
    }

    private suspend fun syncPage() {
        val since = store.syncMeta(SyncMetaKeys.MAP_NEXT_SINCE_MS) ?: 0L
        val page = api.getMapPins(since)
        val receivedAt = nowMs()
        store.transaction {
            if (page.full_snapshot) {
                val keep = page.pins.mapTo(HashSet()) { it.id }
                // Pins changed after the server cut the snapshot are newer than it, not missing from it.
                val cutoff = if (page.server_time_ms > 0) page.server_time_ms else Long.MAX_VALUE
                selectSnapshotCandidates(cutoff).executeAsList()
                    .filter { it.server_id !in keep }
                    .forEach { deleteMapPinRow(it.local_id) }
            }
            page.pins.forEach { upsertMapPin(it, it.my_vote) }
            if (page.server_time_ms > 0) {
                putSyncMeta(SyncMetaKeys.MAP_CLOCK_SKEW_MS, page.server_time_ms - receivedAt)
            }
            val now = serverNow()
            page.removed.forEach { removeMapPin(it, now) }
            // A snapshot is authoritative and may legitimately move the cursor back.
            if (page.full_snapshot) putSyncMeta(SyncMetaKeys.MAP_NEXT_SINCE_MS, page.next_since_ms)
            else advanceSyncMeta(SyncMetaKeys.MAP_NEXT_SINCE_MS, page.next_since_ms)
        }
    }

    /** Re-sends every PENDING pin. Runs on each LIVE transition. */
    suspend fun flushPending() {
        store.pendingMapPins().forEach { schedule(it.client_nonce) }
    }

    /**
     * Inserts the pin locally first, then publishes it. Returns the client nonce.
     * [endsAtMs] is required for EVENT, optional for UTILITY_ALERT and must be 0 otherwise.
     */
    suspend fun createPin(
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
    ): String {
        require(category != MapPinCategory.MAP_PIN_CATEGORY_UNSPECIFIED)
        require(title.isNotBlank())
        require(lat.isFinite() && lng.isFinite())
        val nonce = Uuid.random().toString()
        val permanent = category == MapPinCategory.MAP_PIN_CATEGORY_TOLL_INFRA
        store.transaction {
            val user = selectLocalUser(checkNotNull(storage.userId()) { "No signed-in user" }).executeAsOne()
            insertOptimisticPin(
                clientNonce = nonce,
                category = category.value.toLong(),
                title = title.trim(),
                description = description.trim(),
                latE6 = lat.toE6(),
                lngE6 = lng.toE6(),
                authorId = user.id,
                authorHandle = user.handle,
                authorDisplayName = user.display_name,
                authorAvatarKey = user.avatar_key,
                authorVerifiedBadge = user.verified_badge,
                linkedChannelId = linkedChannelId.takeIf { it != 0L },
                linkedCommunityId = linkedCommunityId.takeIf { it != 0L },
                linkedChannelName = linkedChannelName.ifEmpty { null },
                startsAtMs = startsAtMs,
                expiresAtMs = if (permanent) 0L else endsAtMs,
                permanent = permanent.flag(),
                createdAtMs = serverNow(),
            )
        }
        schedule(nonce)
        return nonce
    }

    suspend fun retryPin(localId: Long) {
        val nonce = store.transaction {
            val row = selectMapPin(localId).executeAsOneOrNull() ?: return@transaction null
            retryFailedPin(row.client_nonce)
            row.client_nonce
        } ?: return
        schedule(nonce)
    }

    private fun schedule(nonce: String) {
        scope.launch { background { publish(nonce) } }
    }

    private suspend fun publish(nonce: String) {
        if (!sendLock.withLock { sending.add(nonce) }) return
        try {
            val row = store.transaction { selectMapPinByNonce(nonce).executeAsOneOrNull() }
                ?.takeIf { it.status == MapPinStatus.PENDING && it.server_id == null } ?: return
            val pin = try {
                api.createMapPin(row.toRequest())
            } catch (e: Exception) {
                currentCoroutineContext().ensureActive()
                val permanent = e is ApiException && e.status.value in 400..499 &&
                    e.status.value !in setOf(408, 425, 429)
                // Offline transient failures stay PENDING and retry on the next LIVE transition.
                if (permanent || ws.state.value == WsConnectionState.LIVE) {
                    store.transaction { markPinFailed(nonce) }
                }
                throw e
            }
            val kept = store.transaction {
                if (selectMapPinByNonce(nonce).executeAsOneOrNull() == null) return@transaction false
                confirmOptimisticPin(clientNonce = nonce, serverId = pin.id)
                upsertMapPin(pin, pin.my_vote)
                true
            }
            // The author discarded the pin while it was in flight.
            if (!kept) api.deleteMapPin(pin.id)
        } finally {
            withContext(NonCancellable) { sendLock.withLock { sending.remove(nonce) } }
        }
    }

    private fun Map_pin.toRequest() = CreateMapPinRequest(
        client_nonce = client_nonce,
        category = MapPinCategory.fromValue(category.toInt()) ?: MapPinCategory.MAP_PIN_CATEGORY_UNSPECIFIED,
        title = title,
        description = description,
        lat = lat_e6 / 1e6,
        lng = lng_e6 / 1e6,
        linked_channel_id = linked_channel_id ?: 0L,
        starts_at_ms = starts_at_ms,
        ends_at_ms = if (permanent == 1L) 0L else expires_at_ms,
    )

    /** Optimistic vote: the pending value shows at once and is rolled back if the request fails. */
    suspend fun vote(localId: Long, value: Int) {
        require(value == 1 || value == -1) { "Vote must be +1 or -1" }
        val sent = value.toLong()
        val serverId = store.transaction {
            val id = selectMapPin(localId).executeAsOneOrNull()?.server_id ?: return@transaction null
            setPendingVote(vote = sent, localId = localId)
            id
        } ?: error("Pin is not published yet")
        val reply = try {
            api.voteMapPin(serverId, value)
        } catch (e: Throwable) {
            withContext(NonCancellable) { store.transaction { settleVote(localId = localId, sent = sent) } }
            throw e
        }
        store.transaction {
            val pin = reply.pin
            if (reply.removed || pin == null) {
                // Crowd-cleared by this vote. The reply has no version, so tombstone the current one.
                val current = selectMapPin(localId).executeAsOneOrNull()
                if (current != null) removeServerPin(version = current.version, removedAtMs = serverNow(), serverId = serverId)
            } else {
                upsertMapPin(pin, myVote = null)
            }
            // A live frame newer than reply.pin may already be stored, so upsertMapPin can skip the pin.
            // The reply's my_vote still has to land before pending_vote is cleared, or the old vote shows.
            setServerVote(myVote = reply.my_vote.toLong(), serverId = serverId)
            settleVote(localId = localId, sent = sent)
        }
    }

    /** Hides the pin at once and restores it if the server refuses. */
    suspend fun deletePin(localId: Long) {
        val row = store.mapPin(localId) ?: return
        val serverId = row.server_id
        if (serverId == null) {
            store.transaction { discardLocalPin(localId) }
            return
        }
        store.transaction { beginDeletePin(localId) }
        try {
            api.deleteMapPin(serverId)
        } catch (e: Throwable) {
            if (e !is ApiException || e.status.value != 404) {
                withContext(NonCancellable) { store.transaction { cancelDeletePin(localId) } }
                throw e
            }
        }
        store.transaction { finishDeletePin(removedAtMs = serverNow(), localId = localId) }
    }

    /** Drops timed pins that expired more than [retainMs] ago, and old tombstones. Permanent pins stay. */
    suspend fun purgeExpired(retainMs: Long = 60 * 60 * 1000L) {
        store.transaction { purgeExpiredPins(serverNow() - retainMs) }
    }
}
