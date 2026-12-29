package tech.jamshedpur.shared.state

import jsr.v1.UpdateProfileRequest
import jsr.v1.UserProfile
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import tech.jamshedpur.shared.repository.JsrRepository
import tech.jamshedpur.shared.ws.WsConnectionState

data class ProfileStoreState(
    val user: UserProfile? = null,
    val connectionState: WsConnectionState = WsConnectionState.DISCONNECTED,
    val latencyMs: Long? = null,
    val mutedCommunityIds: Set<Long> = emptySet(),
    val isSaving: Boolean = false,
    val error: String? = null,
    val savedNotice: String? = null,
)

class ProfileStore internal constructor(
    private val repo: JsrRepository,
    private val auth: AuthStore,
    private val scope: CoroutineScope,
) {
    private val edits = MutableStateFlow(ProfileStoreState())
    val state = combine(edits, auth.state, repo.connectionState, repo.latencyMs) { view, session, status, ms ->
        view.copy(user = session.currentUser, connectionState = status, latencyMs = ms)
    }.stateIn(scope, SharingStarted.Eagerly, ProfileStoreState())

    fun updateProfile(displayName: String?, handle: String?, avatarKey: String? = null) {
        val previous = edits.getAndUpdate { it.copy(isSaving = true, error = null, savedNotice = null) }
        if (previous.isSaving) return
        scope.launch {
            attempt({ error -> edits.update { it.copy(isSaving = false, error = error) } }) {
                auth.setUser(repo.updateProfile(UpdateProfileRequest(handle?.trim(), displayName?.trim(), avatarKey)))
                edits.update { it.copy(isSaving = false, savedNotice = "Profile saved") }
            }
        }
    }

    // The current protocol has no mute endpoint. Preferences last for this login.
    fun toggleMuteCommunity(communityId: Long) = edits.update {
        val ids = it.mutedCommunityIds
        it.copy(mutedCommunityIds = if (communityId in ids) ids - communityId else ids + communityId)
    }

    fun logout() = auth.logout()
}
