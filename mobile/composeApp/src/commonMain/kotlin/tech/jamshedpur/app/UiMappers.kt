package tech.jamshedpur.app

import com.squareup.wire.ProtoAdapter
import jsr.v1.Attachment
import jsr.v1.ChannelKind
import jsr.v1.CommunityMember
import jsr.v1.ReactionCount
import jsr.v1.UserProfile
import okio.ByteString.Companion.decodeBase64
import tech.jamshedpur.app.ui.auth.AuthStep
import tech.jamshedpur.app.ui.auth.AuthUiState
import tech.jamshedpur.app.ui.chat.*
import tech.jamshedpur.app.ui.media.MediaAttachmentUi
import tech.jamshedpur.app.ui.members.publicHandle
import tech.jamshedpur.app.ui.radar.GeoFix
import tech.jamshedpur.app.ui.radar.RadarCategory
import tech.jamshedpur.app.ui.radar.RadarChannelOption
import tech.jamshedpur.app.ui.radar.RadarPinUi
import tech.jamshedpur.app.ui.radar.RadarUiState
import tech.jamshedpur.app.ui.profile.ConnectionDiagnostics
import tech.jamshedpur.app.ui.profile.ConnectionState
import tech.jamshedpur.app.ui.shell.*
import tech.jamshedpur.shared.db.Member
import tech.jamshedpur.shared.db.Message
import tech.jamshedpur.shared.db.Pending_upload
import tech.jamshedpur.shared.state.*
import tech.jamshedpur.shared.ws.WsConnectionState
import kotlin.time.Instant

internal fun AuthStoreState.toAuthUiState(draft: AuthUiState, showDev: Boolean) = draft.copy(
    step = when {
        needsOnboarding -> AuthStep.ONBOARDING
        otpSent && draft.step != AuthStep.LANDING -> AuthStep.OTP_VERIFY
        else -> AuthStep.LANDING
    },
    devOtpHint = devOtpHint.takeIf { showDev },
    busy = isLoading,
    error = errorMessage ?: draft.error,
)

private val WsConnectionState.status: ConnectionStatus
    get() = when (this) {
        WsConnectionState.LIVE -> ConnectionStatus.Online
        WsConnectionState.DISCONNECTED -> ConnectionStatus.Offline
        else -> ConnectionStatus.Connecting
    }

internal fun ProfileStoreState.diagnostics() = ConnectionDiagnostics(
    state = when (connectionState.status) {
        ConnectionStatus.Online -> ConnectionState.LIVE
        ConnectionStatus.Connecting -> ConnectionState.CONNECTING
        ConnectionStatus.Offline -> ConnectionState.OFFLINE
    },
    roundTripMs = latencyMs,
    syncStatus = when (connectionState) {
        WsConnectionState.LIVE -> "Live updates"
        WsConnectionState.DISCONNECTED -> "Offline"
        WsConnectionState.BACKOFF -> "Waiting to reconnect"
        else -> defaultConnectionLabel(connectionState.status)
    },
)

internal fun WorkspaceStoreState.toShellUiState(user: UserProfile?): ShellUiState {
    val visible = channels.filterNot { it.kind == ChannelKind.CHANNEL_KIND_VOICE.value.toLong() }
    return ShellUiState(
        communities = communities.map { row ->
            // The workspace observes channels only for the selected community.
            val current = row.id == selectedCommunityId
            CommunityUi(
                row.id, row.slug, row.name, row.description, initialsOf(row.name), row.invite_code,
                row.category, row.member_count.toInt(),
                unreadCount = if (current) visible.sumOf { it.unread_count.toInt() } else 0,
                mentionCount = if (current) visible.sumOf { it.mention_count.toInt() } else 0,
            )
        },
        selectedCommunityId = selectedCommunityId,
        channels = visible.map {
            ChannelUi(it.id, it.community_id, it.name, it.topic,
                it.kind == ChannelKind.CHANNEL_KIND_ANNOUNCEMENT.value.toLong(),
                it.slowmode_sec.toInt(), it.unread_count.toInt(), it.mention_count.toInt())
        },
        selectedChannelId = selectedChannelId,
        currentUserHandle = user?.handle.orEmpty(),
        currentUserDisplayName = user?.display_name.orEmpty(),
        connectionLabel = defaultConnectionLabel(connectionState.status),
        isOnline = connectionState == WsConnectionState.LIVE,
        connectionStatus = connectionState.status,
    )
}

internal fun RadarPin.toRadarPinUi(userId: Long?, joinedCommunityIds: Set<Long>): RadarPinUi? {
    val radarCategory = RadarCategory.fromWire(category) ?: return null
    val communityId = linkedCommunityId?.takeIf { it != 0L }
    return RadarPinUi(
        localId = localId,
        serverId = serverId,
        category = radarCategory,
        title = title,
        description = description,
        lat = lat,
        lng = lng,
        authorId = authorId,
        authorName = authorDisplayName.ifBlank { publicHandle(authorHandle).orEmpty() },
        createdAtMs = createdAtMs,
        expiresAtMs = expiresAtMs,
        permanent = permanent,
        confirmCount = confirmCount.toInt(),
        clearCount = clearCount.toInt(),
        myVote = myVote.toInt(),
        votePending = votePending,
        linkedCommunityId = communityId,
        linkedChannelId = linkedChannelId?.takeIf { it != 0L },
        linkedChannelName = linkedChannelName,
        linkedCommunityJoined = communityId != null && communityId in joinedCommunityIds,
        isOwn = userId != null && authorId == userId,
        isPending = isPending,
        isFailed = isFailed,
    )
}

/**
 * Radar screen state. Pins may link only to channels of public communities (the server enforces
 * this), so the linker offers the selected community's text channels when that community is public.
 * Moderator status is not exposed to the client, so Tolls/Infra stays disabled in the form.
 */
internal fun MapRadarStoreState.toRadarUiState(
    workspace: WorkspaceStoreState,
    userId: Long?,
    nowMs: Long,
    isLocating: Boolean,
    userLocation: GeoFix?,
    locationSeq: Int,
): RadarUiState {
    val joined = workspace.communities.mapTo(HashSet()) { it.id }
    val current = workspace.communities.find { it.id == workspace.selectedCommunityId }
    val linkable = if (current == null || current.is_public == 0L) emptyList() else workspace.channels
        .filter { it.community_id == current.id && it.kind != ChannelKind.CHANNEL_KIND_VOICE.value.toLong() }
        .map { RadarChannelOption(current.id, it.id, it.name, current.name) }
    return RadarUiState(
        pins = pins.mapNotNull { it.toRadarPinUi(userId, joined) },
        counts = counts.entries.mapNotNull { (wire, count) -> RadarCategory.fromWire(wire)?.let { it to count } }.toMap(),
        filter = filter?.let(RadarCategory::fromWire),
        connectionStatus = connectionState.status,
        selectedPin = selectedPin?.toRadarPinUi(userId, joined),
        nowMs = nowMs,
        isSyncing = isSyncing,
        isLocating = isLocating,
        userLocation = userLocation,
        locationSeq = locationSeq,
        canPostInfra = false,
        linkableChannels = linkable,
    )
}

internal fun Member.toCommunityMember() = CommunityMember(
    user_id, handle, display_name, avatar_key.orEmpty(), verified_badge.toInt(), role_bits, online != 0L,
)

// SyncStorage stores JSON arrays of base64 Wire messages. Skip individual corrupt cache entries.
private fun <T> ProtoAdapter<T>.readCached(json: String?): List<T> {
    if (json.isNullOrBlank() || json == "[]") return emptyList()
    return json.removeSurrounding("[", "]").split(',').mapNotNull { item ->
        val bytes = item.trim().removeSurrounding("\"").decodeBase64() ?: return@mapNotNull null
        runCatching { decode(bytes) }.getOrNull()
    }
}

internal data class Timeline(
    val items: List<ChatTimelineItem>,
    val byId: Map<Long, ChatMessageUi>,
    val media: Map<String, MediaAttachmentUi>,
)

internal fun List<Message>.timeline(userId: Long?, mediaBaseUrl: String): Timeline {
    val originals = associateBy { it.server_id }
    val timestamps = associate { it.local_id.toString() to it.created_at_ms }
    val media = mutableMapOf<String, MediaAttachmentUi>()
    val messages = map { row ->
        val timestamp = Instant.fromEpochMilliseconds(row.created_at_ms).toString()
        val name = row.author_display_name.ifBlank { row.author_handle }
        val deleted = row.deleted != 0L
        ChatMessageUi(
            localKey = row.local_id.toString(),
            serverId = row.server_id,
            clientNonce = row.client_nonce,
            authorId = row.author_id,
            authorHandle = row.author_handle,
            authorDisplayName = name,
            authorInitials = initialsOf(name),
            verifiedBadgeMask = row.author_verified_badge.toInt(),
            body = if (deleted) "" else row.body,
            timestampLabel = timestamp.substring(11, 16) + " UTC",
            dateGroupLabel = timestamp.take(10),
            replyTo = row.reply_to_id?.let { id ->
                val original = originals[id]
                ReplySnippetUi(id, original?.author_display_name ?: "Reply", when {
                    original == null -> "Earlier message"
                    original.deleted != 0L -> "Message deleted"
                    else -> original.body.ifBlank { "Attachment" }.take(160)
                })
            },
            attachments = if (deleted) emptyList() else Attachment.ADAPTER.readCached(row.attachments_json).map { file ->
                val url = file.url.ifBlank { "${mediaBaseUrl.trimEnd('/')}/${file.object_key.trimStart('/')}" }
                val key = file.object_key.ifBlank { url }
                media[key] = MediaAttachmentUi(key, url, file.content_type, file.width, file.height, file.size_bytes)
                ChatAttachmentUi(key, url, file.width, file.height, file.size_bytes)
            },
            reactions = if (deleted) emptyList() else ReactionCount.ADAPTER.readCached(row.reactions_json).map {
                ReactionChipUi(it.emoji, it.count, it.reacted_by_me)
            },
            status = when (row.status) {
                "FAILED" -> MessageSendStatus.FAILED
                "PENDING" -> MessageSendStatus.PENDING
                else -> MessageSendStatus.SENT
            },
            isOwnMessage = row.author_id == userId,
            isEdited = row.edited_at_ms != null,
            isDeleted = deleted,
        )
    }
    return Timeline(
        buildChatTimeline(messages) { timestamps.getValue(it.localKey) },
        messages.mapNotNull { message -> message.serverId?.let { it to message } }.toMap(),
        media,
    )
}

// Keep the composer consistent with backend/pkg/rbac.CanSendInChannel.
private const val Send = 1L shl 1
private const val ManageChannels = 1L shl 5
private const val Admin = 1L shl 7

internal fun ChatStoreState.toChatUiState(
    channel: ChannelUi,
    members: Map<Long, Member>,
    userId: Long?,
    timeline: Timeline,
): ChatUiState {
    val roles = members[userId]?.role_bits
    val canSend = if (roles == null) !channel.isAnnouncement else
        roles and Admin != 0L || (roles and Send != 0L && (!channel.isAnnouncement || roles and ManageChannels != 0L))
    return ChatUiState(
        channelName = channel.name,
        channelTopic = channel.topic,
        isAnnouncement = channel.isAnnouncement,
        canSend = canSend,
        slowmodeRemainingSec = slowmodeRemainingSec,
        connectionBanner = when (connectionState.status) {
            ConnectionStatus.Online -> null
            ConnectionStatus.Offline -> "Offline • Messages will queue"
            ConnectionStatus.Connecting -> "Connecting…"
        },
        items = timeline.items,
        typingUsers = typingUsers.filterNot { it == userId }.map { members[it]?.display_name ?: "Someone" },
        unreadJumpCount = channel.unreadCount,
        replyingTo = replyingToMessageId?.let { timeline.byId[it] },
        composerText = composerText,
        pendingAttachmentCount = pendingUploads.size,
        isLoadingHistory = loadingHistory,
    )
}

internal val Pending_upload.ready: Boolean
    get() = !object_key.isNullOrBlank() && state !in setOf("QUEUED", "UPLOADING", "FAILED")

internal fun Pending_upload.preview(size: Long) = MediaAttachmentUi(
    objectKey = client_nonce, url = local_uri, contentType = content_type,
    width = 0, height = 0, sizeBytes = size,
    uploadProgress = if (ready) null else 0f, failed = state == "FAILED",
)
