package tech.jamshedpur.shared.db

import app.cash.sqldelight.Query
import jsr.v1.MessageAck
import jsr.v1.MessageCreated
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.Channel as SignalChannel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.flow.flowOn
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

/** Keys of the sync_meta table. */
object SyncMetaKeys {
    /** ListMapPinsResponse.next_since_ms, passed back as ?since=. */
    const val MAP_NEXT_SINCE_MS = "map_next_since_ms"
    const val MAP_CLOCK_SKEW_MS = "map_clock_skew_ms"
}

/** Share one store per database. The caller owns the driver's lifetime. */
class JsrLocalStore(
    private val database: JsrDatabase,
    private val dispatcher: CoroutineDispatcher = Dispatchers.Default,
) {
    private val queries = database.jsrQueries
    private val access = Mutex()

    // A non-suspending block keeps the SQLDelight transaction on one thread.
    suspend fun <T> transaction(block: JsrQueries.() -> T): T = withContext(dispatcher) {
        access.withLock {
            database.transactionWithResult { queries.block() }
        }
    }

    fun observeCommunities(): Flow<List<Community>> = queries.selectCommunities().rows()

    fun observeChannels(communityId: Long): Flow<List<Channel>> =
        queries.selectChannels(communityId).rows()

    fun observeMessages(
        channelId: Long,
        pageSize: Long = 50,
        offset: Long = 0,
    ): Flow<List<Message>> {
        require(pageSize > 0 && offset >= 0)
        return queries.observeMessages(channelId, pageSize, offset).rows()
    }

    fun observeMembers(communityId: Long): Flow<List<Member>> =
        queries.selectMembers(communityId).rows()

    fun observeReadState(channelId: Long): Flow<Read_state?> =
        queries.selectReadState(channelId).observe { executeAsOneOrNull() }

    fun observePendingUploads(): Flow<List<Pending_upload>> = queries.selectPendingUploads().rows()

    /** Visible Radar pins, including unpublished ones. Expiry filtering is the caller's job. */
    fun observeMapPins(): Flow<List<Map_pin>> = queries.selectMapPins().rows()

    fun observeSyncMeta(key: String): Flow<Long?> =
        queries.selectSyncMeta(key).observe { executeAsOneOrNull() }

    /** Server clock minus device clock, from the last map sync. 0 until the first sync. */
    fun observeMapClockSkewMs(): Flow<Long> =
        observeSyncMeta(SyncMetaKeys.MAP_CLOCK_SKEW_MS).map { it ?: 0L }.distinctUntilChanged()

    suspend fun syncMeta(key: String): Long? = transaction { selectSyncMeta(key).executeAsOneOrNull() }

    suspend fun mapPin(localId: Long): Map_pin? = transaction { selectMapPin(localId).executeAsOneOrNull() }

    suspend fun pendingMapPins(): List<Map_pin> = transaction { selectPendingPins().executeAsList() }

    /** Drops expired timed pins and tombstones last touched before [beforeMs] (server clock). */
    suspend fun purgeExpiredMapPins(beforeMs: Long) {
        transaction { purgeExpiredPins(beforeMs) }
    }

    suspend fun reconcile(ack: MessageAck) {
        transaction {
            reconcileAck(ack.message_id, ack.created_at_ms, ack.channel_id, ack.client_nonce)
        }
    }

    /** The caller supplies the JSON encoding for non-empty repeated protobuf fields. */
    suspend fun reconcile(
        event: MessageCreated,
        attachmentsJson: String? = null,
        reactionsJson: String? = null,
    ) {
        val message = requireNotNull(event.message)
        require(message.attachments.isEmpty() || attachmentsJson != null)
        require(message.reactions.isEmpty() || reactionsJson != null)
        transaction {
            reconcileCreated(
                serverId = message.id,
                channelId = message.channel_id,
                authorId = message.author_id,
                handle = message.author_handle,
                displayName = message.author_display_name,
                avatarKey = message.author_avatar_key.ifEmpty { null },
                badge = message.author_verified_badge.toLong(),
                nonce = message.client_nonce,
                body = message.body,
                replyToId = message.reply_to_id.takeUnless { it == 0L },
                attachments = attachmentsJson,
                reactions = reactionsJson,
                createdAt = message.created_at_ms,
                editedAt = message.edited_at_ms.takeUnless { it == 0L },
                deleted = if (message.deleted) 1 else 0,
            )
        }
    }

    private fun <T : Any> Query<T>.rows() = observe { executeAsList() }

    private fun <T : Any, R> Query<T>.observe(read: Query<T>.() -> R): Flow<R> = flow {
        val changes = SignalChannel<Unit>(SignalChannel.CONFLATED)
        val listener = Query.Listener { changes.trySend(Unit) }
        addListener(listener)
        try {
            changes.trySend(Unit)
            for (change in changes) {
                val snapshot = access.withLock { read() }
                emit(snapshot)
            }
        } finally {
            removeListener(listener)
            changes.close()
        }
    }.flowOn(dispatcher).distinctUntilChanged()
}
