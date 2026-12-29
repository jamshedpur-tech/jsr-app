package tech.jamshedpur.shared.state

import jsr.v1.ChannelKind
import jsr.v1.CreateChannelRequest
import jsr.v1.CreateCommunityRequest
import jsr.v1.JoinCommunityRequest
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import tech.jamshedpur.shared.db.*
import tech.jamshedpur.shared.repository.JsrRepository
import tech.jamshedpur.shared.sync.SyncStorage
import tech.jamshedpur.shared.ws.*

data class WorkspaceStoreState(
    val communities: List<Community> = emptyList(),
    val channels: List<Channel> = emptyList(),
    val members: List<Member> = emptyList(),
    val connectionState: WsConnectionState = WsConnectionState.DISCONNECTED,
    val latencyMs: Long? = null,
    val selectedCommunityId: Long? = null,
    val selectedChannelId: Long? = null,
    val error: String? = null,
)

@OptIn(ExperimentalCoroutinesApi::class)
class WorkspaceStore internal constructor(
    private val repo: JsrRepository,
    private val storage: SyncStorage,
    private val ws: WsSessionManager,
    private val scope: CoroutineScope,
    private val auth: AuthStore,
) {
    private data class Selection(val community: Long? = null, val channel: Long? = null)
    private val selection = MutableStateFlow(Selection())
    private val error = MutableStateFlow<String?>(null)
    private val communities = auth.state.map { it.isAuthenticated }.distinctUntilChanged()
        .flatMapLatest { if (it) repo.observeCommunities() else flowOf(emptyList()) }
        .stateIn(scope, SharingStarted.Eagerly, emptyList())

    private val contents = combine(communities, selection) { rows, selected ->
        rows.find { it.id == selected.community }?.id ?: rows.firstOrNull()?.id
    }.distinctUntilChanged().flatMapLatest { id ->
        if (id == null) flowOf(WorkspaceStoreState())
        else combine(repo.observeChannels(id), repo.observeMembers(id), selection, communities) {
            channels, members, selected, rows ->
            val channel = channels.find { it.id == selected.channel && id == selected.community }
                ?: channels.firstOrNull { it.kind != ChannelKind.CHANNEL_KIND_VOICE.value.toLong() }
            WorkspaceStoreState(rows, channels, members, selectedCommunityId = id,
                selectedChannelId = channel?.id)
        }
    }

    val state = combine(contents, repo.connectionState, repo.latencyMs, error) { data, status, ms, failure ->
        data.copy(connectionState = status, latencyMs = ms, error = failure)
    }.stateIn(scope, SharingStarted.Eagerly, WorkspaceStoreState())

    init {
        scope.launch {
            state.map { it.selectedCommunityId }.distinctUntilChanged().collectLatest { id ->
                if (id != null) attempt({ error.value = it }) { repo.refreshMembers(id) }
            }
        }
        scope.launch {
            state.map { it.selectedChannelId to it.connectionState }.distinctUntilChanged().collectLatest { (id, status) ->
                if (id != null && status == WsConnectionState.LIVE) {
                    attempt({ error.value = it }) { subscribeAndRead(id) }
                }
            }
        }
    }

    private suspend fun subscribeAndRead(id: Long) {
        // subscribeChannels replaces the set. Keep the other joined channels live.
        val (ids, latest) = storage.store.transaction {
            val channel = selectChannel(id).executeAsOne()
            val newest = observeMessages(id, 50, 0).executeAsList().maxOfOrNull { it.server_id ?: 0 } ?: 0
            storage.cursors().map { it.channel_id }.toSet() to
                maxOf(channel.last_message_id, channel.last_read_id, newest)
        }
        ws.subscribeChannels(ids + id)
        if (latest > 0) repo.ackRead(id, latest)
    }

    fun selectCommunity(id: Long) { selection.value = Selection(id) }

    fun selectChannel(id: Long) {
        val channel = state.value.channels.find { it.id == id } ?: return
        if (state.value.selectedChannelId == id && ws.state.value == WsConnectionState.LIVE) {
            action { subscribeAndRead(id) }
        }
        selection.value = Selection(channel.community_id, id)
    }

    /** Deep link into any joined community's channel, e.g. from a Radar Event pin. */
    fun openChannel(communityId: Long, channelId: Long) {
        val current = state.value
        if (current.selectedCommunityId == communityId && current.selectedChannelId == channelId &&
            ws.state.value == WsConnectionState.LIVE
        ) {
            action { subscribeAndRead(channelId) }
        }
        selection.value = Selection(communityId, channelId)
    }

    private fun action(block: suspend () -> Unit) {
        error.value = null
        scope.launch { attempt({ error.value = it }, block) }
    }

    fun createCommunity(name: String, description: String, category: String, isPublic: Boolean) = action {
        val slug = name.lowercase().replace(Regex("[^a-z0-9]+"), "-").trim('-')
        selectCommunity(repo.createCommunity(CreateCommunityRequest(slug, name.trim(), description,
            is_public = isPublic, category = category)).id)
    }

    internal suspend fun join(target: String, knownId: Long? = null) {
        val key = target.trim()
        require(key.isNotEmpty())
        val id = knownId ?: repo.discoverCommunities().find { it.slug.equals(key, true) }?.id
        val request = if (id != null) JoinCommunityRequest(community_id = id)
            else JoinCommunityRequest(invite_code = key)
        selectCommunity(repo.joinCommunity(request).id)
    }

    fun joinCommunity(inviteCodeOrSlug: String) = action { join(inviteCodeOrSlug) }

    fun createChannel(communityId: Long, name: String, topic: String, kind: ChannelKind, slowmodeSec: Int) = action {
        val channel = repo.createChannel(CreateChannelRequest(communityId, name.trim(), topic, kind, slowmodeSec))
        selection.value = Selection(communityId, channel.id)
    }

    fun refreshBootstrap() = action { auth.bootstrap() }
}
