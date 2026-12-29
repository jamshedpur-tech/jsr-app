package tech.jamshedpur.shared.sync

import app.cash.sqldelight.db.QueryResult
import app.cash.sqldelight.db.SqlDriver
import com.squareup.wire.ProtoAdapter
import jsr.v1.*
import okio.ByteString.Companion.decodeBase64
import okio.ByteString.Companion.toByteString
import tech.jamshedpur.shared.db.JsrDatabase
import tech.jamshedpur.shared.db.JsrLocalStore
import tech.jamshedpur.shared.db.JsrQueries
import tech.jamshedpur.shared.db.Local_user

// JSON arrays of base64 Wire values preserve unknown fields across offline retries.
internal fun <T> ProtoAdapter<T>.pack(items: List<T>): String? =
    items.takeIf { it.isNotEmpty() }?.joinToString(",", "[", "]") {
        "\"${encode(it).toByteString().base64()}\""
    }

internal fun <T> ProtoAdapter<T>.unpack(json: String?): List<T> =
    if (json == null || json == "[]") emptyList()
    else json.removeSurrounding("[", "]").split(',').map {
        decode(requireNotNull(it.trim().removeSurrounding("\"").decodeBase64()))
    }

internal fun Boolean.flag() = if (this) 1L else 0L

internal fun JsrQueries.save(user: UserProfile, now: Long) = with(user) {
    upsertLocalUser(Local_user(id, handle, display_name, avatar_key.ifEmpty { null }, email,
        verified_badge.toLong(), now))
}

internal fun JsrQueries.save(item: Community, now: Long) = with(item) {
    upsertCommunity(slug, name, description, icon_key.ifEmpty { null }, owner_id, invite_code,
        is_public.flag(), member_count.toLong(), category, 1, now, id)
}

internal fun JsrQueries.save(item: Channel) = with(item) {
    upsertChannel(community_id, name, topic, kind.value.toLong(), slowmode_sec.toLong(),
        position.toLong(), last_message_id, last_read_id, unread_count.toLong(), mention_count.toLong(), id)
    upsertReadState(id, last_read_id, mention_count.toLong())
}

internal fun JsrQueries.merge(item: Message) = with(item) {
    reconcileCreated(id, channel_id, author_id, author_handle, author_display_name,
        author_avatar_key.ifEmpty { null }, author_verified_badge.toLong(),
        client_nonce.ifEmpty { "server-$id" }, if (deleted) "" else body, reply_to_id.takeIf { it != 0L },
        if (deleted) null else Attachment.ADAPTER.pack(attachments),
        if (deleted) null else ReactionCount.ADAPTER.pack(reactions),
        created_at_ms, edited_at_ms.takeIf { it != 0L }, deleted.flag())
}

/**
 * One database per account. Supply the same driver used to construct the store.
 * Keep supplemental queries absent from JsrQueries inside the store's transaction lock.
 */
class SyncStorage(
    private val driver: SqlDriver,
    val store: JsrLocalStore = JsrLocalStore(JsrDatabase(driver)),
) {
    internal fun userId(): Long? = driver.executeQuery(null, "SELECT id FROM local_user LIMIT 1", {
        QueryResult.Value(if (it.next().value) it.getLong(0) else null)
    }, 0).value

    internal fun cursors() = driver.executeQuery(null, """
        SELECT c.id, COALESCE(r.last_synced_id, 0)
        FROM channel c JOIN community g ON g.id = c.community_id
        LEFT JOIN read_state r ON r.channel_id = c.id
        WHERE g.is_joined = 1 ORDER BY c.id
    """.trimIndent(), { cursor ->
        QueryResult.Value(buildList {
            while (cursor.next().value) add(SyncChannelCursor(cursor.getLong(0)!!, cursor.getLong(1)!!))
        })
    }, 0).value

    internal fun pending(user: Long) = driver.executeQuery(null, """
        SELECT channel_id, client_nonce FROM message
        WHERE author_id = ? AND status = 'PENDING' ORDER BY local_id
    """.trimIndent(), { cursor ->
        QueryResult.Value(buildList {
            while (cursor.next().value) add(cursor.getLong(0)!! to cursor.getString(1)!!)
        })
    }, 1) { bindLong(0, user) }.value

    internal suspend fun retry(channelId: Long, nonce: String) {
        val changed = store.transaction {
            driver.execute(null, """
                UPDATE message SET status = 'PENDING'
                WHERE channel_id = ? AND client_nonce = ? AND status = 'FAILED'
            """.trimIndent(), 2) {
                bindLong(0, channelId)
                bindString(1, nonce)
            }.value
        }
        if (changed > 0) driver.notifyListeners("message")
    }

    internal suspend fun react(event: ReactionUpdated) = store.transaction {
        val json = driver.executeQuery(null,
            "SELECT reactions_json FROM message WHERE channel_id = ? AND server_id = ?", {
                QueryResult.Value(if (it.next().value) it.getString(0) else null)
            }, 2) {
            bindLong(0, event.channel_id)
            bindLong(1, event.message_id)
        }.value
        val counts = ReactionCount.ADAPTER.unpack(json).associateBy { it.emoji }.toMutableMap()
        val mine = if (event.user_id == userId()) event.added else counts[event.emoji]?.reacted_by_me == true
        if (event.count == 0) counts.remove(event.emoji)
        else counts[event.emoji] = ReactionCount(event.emoji, event.count, mine)
        updateReactions(ReactionCount.ADAPTER.pack(counts.values.toList()), event.channel_id, event.message_id)
    }
}
