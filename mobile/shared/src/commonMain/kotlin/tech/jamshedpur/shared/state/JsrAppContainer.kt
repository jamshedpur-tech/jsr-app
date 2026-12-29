package tech.jamshedpur.shared.state

import io.ktor.client.engine.HttpClientEngine
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow
import kotlin.time.TimeSource
import tech.jamshedpur.shared.db.*
import tech.jamshedpur.shared.network.*
import tech.jamshedpur.shared.repository.JsrRepository
import tech.jamshedpur.shared.sync.SyncStorage
import tech.jamshedpur.shared.ws.*
import kotlin.uuid.Uuid

/** Logout clears the account cache before the next session. Injected HTTP engines remain caller-owned. */
class JsrAppContainer(
    driverFactory: DatabaseDriverFactory,
    val tokenStorage: TokenStorage,
    baseUrl: String = "https://api.jamshedpur.tech",
    private val wsUrl: String = "wss://ws.jamshedpur.tech/ws",
    deviceId: String = Uuid.random().toString(),
    dispatcher: CoroutineDispatcher = Dispatchers.Default,
    engine: HttpClientEngine? = null,
    private val transport: WsTransport? = null,
    private val timeSource: TimeSource = TimeSource.Monotonic,
    allowDevAuth: Boolean = false,
) : AutoCloseable {
    private val lifetime = SupervisorJob()
    private val scope = CoroutineScope(lifetime + dispatcher)
    private val driver = driverFactory.createDriver()
    val localStore = JsrLocalStore(JsrDatabase(driver), dispatcher)
    private val storage = SyncStorage(driver, localStore)
    val api = JsrApiClient(baseUrl, tokenStorage, engine) { expireSession() }
    private val foreground = MutableStateFlow(true)

    // JsrRepository constructs exactly one DeltaSyncEngine and OptimisticSendQueue per login.
    private inner class Session {
        val job = SupervisorJob(lifetime)
        val sessionScope = scope + job
        private val start = timeSource.markNow()
        val ws = WsSessionManager(sessionScope, transport ?: KtorWsTransport(api.httpClient, wsUrl),
            tokenStorage, nowMs = { start.elapsedNow().inWholeMilliseconds })
        val repository = JsrRepository(storage, api, ws, sessionScope)
        val workspace = WorkspaceStore(repository, storage, ws, sessionScope, authStore)
        val chat = ChatStore(repository, localStore, ws, sessionScope, workspace)
        val discover = DiscoverStore(repository, workspace, sessionScope)
        val profile = ProfileStore(repository, authStore, sessionScope)
        val radar = MapRadarStore(repository, ws, sessionScope, foreground)
    }

    val authStore: AuthStore = AuthStore(scope, tokenStorage, storage, deviceId,
        allowDevAuth = allowDevAuth, repository = { repository }, reset = { resetSession() },
        afterBootstrap = { if (!foreground.value) ws.onAppBackgrounded() })
    private val active = MutableStateFlow(Session())
    val repository get() = active.value.repository
    val ws get() = active.value.ws
    // Bind these stores inside the authenticated screen tree. Logout retires that tree.
    val workspaceStore get() = active.value.workspace
    val chatStore get() = active.value.chat
    val discoverStore get() = active.value.discover
    val profileStore get() = active.value.profile
    val mapRadarStore: MapRadarStore get() = active.value.radar

    init {
        lifetime.invokeOnCompletion {
            try {
                api.close()
            } finally {
                driver.close()
            }
        }
        scope.launch {
            foreground.collect { visible ->
                if (visible) ws.onAppForegrounded() else ws.onAppBackgrounded()
            }
        }
        authStore.restore()
    }

    private fun expireSession() = authStore.sessionExpired()

    private suspend fun resetSession() {
        val previous = active.value
        previous.job.cancelAndJoin()
        try {
            previous.repository.logout()
        } finally {
            withContext(NonCancellable) {
                localStore.transaction { clearAll() }
            }
            if (lifetime.isActive) active.value = Session()
        }
    }

    fun onAppForegrounded() {
        foreground.value = true
    }

    fun onAppBackgrounded() {
        foreground.value = false
    }

    override fun close() = lifetime.cancel()
}

internal suspend fun attempt(onError: (String) -> Unit, action: suspend () -> Unit) {
    try {
        action()
    } catch (failure: Exception) {
        currentCoroutineContext().ensureActive()
        onError(failure.message ?: "Request failed")
    }
}
