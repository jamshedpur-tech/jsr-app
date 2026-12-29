package tech.jamshedpur.shared.state

import jsr.v1.CreateReportRequest
import jsr.v1.MapPinCategory
import jsr.v1.ReportReason
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import tech.jamshedpur.shared.db.Map_pin
import tech.jamshedpur.shared.repository.JsrRepository
import tech.jamshedpur.shared.ws.WsConnectionState
import tech.jamshedpur.shared.ws.WsSessionManager
import kotlin.time.Clock

/** A visible Radar pin with the viewer's optimistic vote already folded into the counts. */
data class RadarPin(
    val localId: Long,
    val serverId: Long?,
    val clientNonce: String,
    val category: MapPinCategory,
    val title: String,
    val description: String,
    val latE6: Long,
    val lngE6: Long,
    val authorId: Long,
    val authorHandle: String,
    val authorDisplayName: String,
    val authorAvatarKey: String?,
    val authorVerifiedBadge: Long,
    val linkedChannelId: Long?,
    val linkedCommunityId: Long?,
    val linkedChannelName: String?,
    val startsAtMs: Long,
    /** 0 when [permanent] or when the server set no expiry. */
    val expiresAtMs: Long,
    val permanent: Boolean,
    val confirmCount: Long,
    val clearCount: Long,
    /** -1, 0 or +1, including a vote still in flight. */
    val myVote: Long,
    val votePending: Boolean,
    val createdAtMs: Long,
    val isPending: Boolean,
    val isFailed: Boolean,
) {
    val lat: Double get() = latE6 / 1e6
    val lng: Double get() = lngE6 / 1e6
}

data class MapRadarStoreState(
    /** Active pins that match [filter]. */
    val pins: List<RadarPin> = emptyList(),
    /** Active pins per category, ignoring [filter], for chip badges. */
    val counts: Map<MapPinCategory, Int> = emptyMap(),
    /** null shows every category. */
    val filter: MapPinCategory? = null,
    val isOpen: Boolean = false,
    val isSyncing: Boolean = false,
    val connectionState: WsConnectionState = WsConnectionState.DISCONNECTED,
    val selectedPinLocalId: Long? = null,
    val selectedPin: RadarPin? = null,
    val error: String? = null,
)

/** permanent == 1 or expires_at_ms == 0 never expires. */
internal fun Map_pin.isExpired(serverNowMs: Long) =
    permanent == 0L && expires_at_ms > 0L && expires_at_ms <= serverNowMs

private fun Map_pin.toRadarPin(): RadarPin {
    val vote = pending_vote ?: my_vote
    fun adjust(count: Long, side: Long) =
        (count + (if (vote == side) 1 else 0) - (if (my_vote == side) 1 else 0)).coerceAtLeast(0)
    return RadarPin(
        localId = local_id,
        serverId = server_id,
        clientNonce = client_nonce,
        category = MapPinCategory.fromValue(category.toInt()) ?: MapPinCategory.MAP_PIN_CATEGORY_UNSPECIFIED,
        title = title,
        description = description,
        latE6 = lat_e6,
        lngE6 = lng_e6,
        authorId = author_id,
        authorHandle = author_handle,
        authorDisplayName = author_display_name,
        authorAvatarKey = author_avatar_key,
        authorVerifiedBadge = author_verified_badge,
        linkedChannelId = linked_channel_id,
        linkedCommunityId = linked_community_id,
        linkedChannelName = linked_channel_name,
        startsAtMs = starts_at_ms,
        expiresAtMs = expires_at_ms,
        permanent = permanent == 1L,
        confirmCount = adjust(confirm_count, 1),
        clearCount = adjust(clear_count, -1),
        myVote = vote,
        votePending = pending_vote != null,
        createdAtMs = created_at_ms,
        isPending = status == "PENDING",
        isFailed = status == "FAILED",
    )
}

/**
 * Jamshedpur Radar screen state. Pins load eagerly from SQLDelight, so opening the screen reads
 * cached pins synchronously. Expired timed pins drop out on one shared timer, offline included.
 * While the screen is open and the app is visible the store subscribes to live deltas, then syncs.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class MapRadarStore internal constructor(
    private val repo: JsrRepository,
    private val ws: WsSessionManager,
    private val scope: CoroutineScope,
    private val appVisible: StateFlow<Boolean>,
    private val nowMs: () -> Long = { Clock.System.now().toEpochMilliseconds() },
) {
    private data class Ui(
        val filter: MapPinCategory? = null,
        val isOpen: Boolean = false,
        val isSyncing: Boolean = false,
        val selected: Long? = null,
        val error: String? = null,
    )
    private val ui = MutableStateFlow(Ui())

    // Sleeps until the next expiry, never polls. A new row set or skew restarts the timer.
    private val active: StateFlow<List<RadarPin>> =
        combine(repo.observeMapPins(), repo.observeMapClockSkewMs()) { rows, skew -> rows to skew }
            .transformLatest<Pair<List<Map_pin>, Long>, List<RadarPin>> { (rows, skew) ->
                while (true) {
                    val now = nowMs() + skew
                    val live = rows.filterNot { it.isExpired(now) }
                    emit(live.map { it.toRadarPin() })
                    val next = live.filter { it.permanent == 0L && it.expires_at_ms > 0L }
                        .minOfOrNull { it.expires_at_ms } ?: break
                    delay((next - now).coerceAtLeast(1))
                }
            }
            .distinctUntilChanged()
            .stateIn(scope, SharingStarted.Eagerly, emptyList())

    val state: StateFlow<MapRadarStoreState> = combine(active, ui, repo.connectionState) { pins, view, status ->
        MapRadarStoreState(
            pins = if (view.filter == null) pins else pins.filter { it.category == view.filter },
            counts = pins.groupingBy { it.category }.eachCount(),
            filter = view.filter,
            isOpen = view.isOpen,
            isSyncing = view.isSyncing,
            connectionState = status,
            selectedPinLocalId = view.selected,
            selectedPin = view.selected?.let { id -> pins.find { it.localId == id } },
            error = view.error,
        )
    }.stateIn(scope, SharingStarted.Eagerly, MapRadarStoreState())

    init {
        scope.launch {
            var subscribed = false
            combine(ui.map { it.isOpen }, appVisible) { open, visible -> open && visible }
                .distinctUntilChanged()
                .collectLatest { watching ->
                    if (!watching) {
                        if (subscribed) {
                            // Absorbs rotation, quick re-entry and short trips to the background.
                            delay(UNSUBSCRIBE_GRACE_MS)
                            ws.unsubscribeMap()
                            subscribed = false
                        }
                        return@collectLatest
                    }
                    // Subscribe first, then GET: no gap between the HTTP page and live frames.
                    subscribed = true
                    attempt({ error -> ui.update { it.copy(error = error) } }) { ws.subscribeMap() }
                    ws.state.filter { it == WsConnectionState.LIVE }.collect { refresh() }
                }
        }
        scope.launch {
            repo.mapSyncErrors.collect { e -> ui.update { it.copy(error = e.message ?: "Radar sync failed") } }
        }
    }

    private suspend fun refresh() {
        ui.update { it.copy(isSyncing = true) }
        try {
            attempt({ error -> ui.update { it.copy(error = error) } }) { repo.syncMapPins() }
        } finally {
            ui.update { it.copy(isSyncing = false) }
        }
    }

    private fun action(block: suspend () -> Unit) {
        ui.update { it.copy(error = null) }
        scope.launch { attempt({ error -> ui.update { it.copy(error = error) } }, block) }
    }

    fun enter() {
        ui.update { it.copy(isOpen = true, error = null) }
        scope.launch { attempt({}) { repo.purgeExpiredMapPins() } }
    }

    fun exit() = ui.update { it.copy(isOpen = false, selected = null) }

    fun setFilter(category: MapPinCategory?) = ui.update {
        val keep = it.selected?.let { id -> active.value.find { pin -> pin.localId == id } }
            ?.takeIf { pin -> category == null || pin.category == category }
        it.copy(filter = category, selected = keep?.localId)
    }

    fun selectPin(localId: Long?) = ui.update { it.copy(selected = localId) }

    fun clearError() = ui.update { it.copy(error = null) }

    fun createPin(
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
    ) = action {
        repo.createMapPin(category, title, description, lat, lng, linkedChannelId, linkedCommunityId,
            linkedChannelName, startsAtMs, endsAtMs)
    }

    /** [value] is +1 (confirm) or -1 (clear). The counts update before the request completes. */
    fun vote(localId: Long, value: Int) = action { repo.voteMapPin(localId, value) }

    fun deletePin(localId: Long) {
        ui.update { if (it.selected == localId) it.copy(selected = null) else it }
        action { repo.deleteMapPin(localId) }
    }

    fun retryPin(localId: Long) = action { repo.retryMapPin(localId) }

    fun reportPin(localId: Long, reason: ReportReason, notes: String) = action {
        val pin = checkNotNull(active.value.find { it.localId == localId }) { "Pin is no longer on the map" }
        val serverId = checkNotNull(pin.serverId) { "Pin is not published yet" }
        repo.createReport(CreateReportRequest(target_user_id = pin.authorId, reason = reason, notes = notes),
            mapPinId = serverId)
    }

    private companion object {
        const val UNSUBSCRIBE_GRACE_MS = 1_000L
    }
}
