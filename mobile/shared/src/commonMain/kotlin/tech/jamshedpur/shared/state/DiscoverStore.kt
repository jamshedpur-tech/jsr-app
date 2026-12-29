package tech.jamshedpur.shared.state

import jsr.v1.Community
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import tech.jamshedpur.shared.repository.JsrRepository

data class DiscoverStoreState(
    val query: String = "",
    val selectedCategory: String? = null,
    val results: List<Community> = emptyList(),
    val isLoading: Boolean = false,
    val joiningIds: Set<Long> = emptySet(),
    val error: String? = null,
)

class DiscoverStore internal constructor(
    private val repo: JsrRepository,
    private val workspace: WorkspaceStore,
    private val scope: CoroutineScope,
) {
    private val mutable = MutableStateFlow(DiscoverStoreState())
    val state = mutable.asStateFlow()
    private var searchJob: Job? = null

    fun search(query: String, category: String? = null) {
        searchJob?.cancel()
        mutable.update { it.copy(query = query, selectedCategory = category, isLoading = true, error = null) }
        searchJob = scope.launch {
            attempt({ error -> mutable.update { it.copy(isLoading = false, error = error) } }) {
                val results = repo.discoverCommunities().filter { item ->
                    (category.isNullOrBlank() || category.equals("all", true) || category.equals(item.category, true)) &&
                        listOf(item.name, item.description, item.slug).any { it.contains(query.trim(), true) }
                }
                ensureActive()
                mutable.update { it.copy(results = results, isLoading = false) }
            }
        }
    }

    fun join(inviteOrSlug: String) {
        val key = inviteOrSlug.trim()
        val id = state.value.results.find { it.slug.equals(key, true) || it.invite_code == key }?.id
        if (id != null && id in mutable.getAndUpdate { it.copy(joiningIds = it.joiningIds + id) }.joiningIds) return
        mutable.update { it.copy(error = null) }
        scope.launch {
            try {
                attempt({ error -> mutable.update { it.copy(error = error) } }) { workspace.join(key, id) }
            } finally {
                if (id != null) mutable.update { it.copy(joiningIds = it.joiningIds - id) }
            }
        }
    }
}
