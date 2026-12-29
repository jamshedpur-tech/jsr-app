package tech.jamshedpur.shared.state

import jsr.v1.*
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import tech.jamshedpur.shared.network.TokenStorage
import tech.jamshedpur.shared.repository.JsrRepository
import tech.jamshedpur.shared.sync.SyncStorage
import tech.jamshedpur.shared.sync.save
import kotlin.time.Clock

data class AuthStoreState(
    val isAuthenticated: Boolean = false,
    val needsOnboarding: Boolean = false,
    val isLoading: Boolean = false,
    val email: String = "",
    val otpSent: Boolean = false,
    val devOtpHint: String? = null,
    val errorMessage: String? = null,
    val currentUser: UserProfile? = null,
)

class AuthStore internal constructor(
    private val scope: CoroutineScope,
    private val tokens: TokenStorage,
    private val storage: SyncStorage,
    private val deviceId: String,
    private val repository: () -> JsrRepository,
    private val reset: suspend () -> Unit,
    private val afterBootstrap: suspend () -> Unit,
    private val allowDevAuth: Boolean = false,
) {
    private val mutable = MutableStateFlow(AuthStoreState(isLoading = true))
    val state = mutable.asStateFlow()
    private val lock = Mutex()

    private fun action(block: suspend () -> Unit) {
        scope.launch {
            lock.withLock {
                mutable.update { it.copy(isLoading = true, errorMessage = null) }
                try {
                    attempt({ error -> mutable.update { it.copy(errorMessage = error) } }, block)
                } finally {
                    mutable.update { it.copy(isLoading = false) }
                }
            }
        }
    }

    private suspend fun cachedUser() = storage.store.transaction {
        storage.userId()?.let { selectLocalUser(it).executeAsOne() }?.let {
            UserProfile(it.id, it.handle, it.display_name, it.avatar_key.orEmpty(), it.email,
                it.verified_badge.toInt())
        }
    }

    internal fun restore() = action {
        if (tokens.read() != null) {
            publishSession(cachedUser())
            bootstrap()
        }
    }

    internal suspend fun bootstrap() {
        repository().bootstrap()
        afterBootstrap()
        cachedUser()?.let(::setUser)
    }

    private fun AuthStoreState.withUser(user: UserProfile) = copy(
        currentUser = user, email = user.email,
        // The auth service assigns this handle until the first profile edit.
        needsOnboarding = user.handle.isBlank() || user.display_name.isBlank() ||
            user.handle == "u_${user.id}",
    )

    private fun publishSession(user: UserProfile?) {
        val session = AuthStoreState(isAuthenticated = true)
        mutable.value = if (user == null) session else session.withUser(user)
    }

    internal fun setUser(user: UserProfile) = mutable.update {
        if (it.isAuthenticated) it.withUser(user) else it
    }

    fun requestOtp(email: String) = action {
        mutable.value = AuthStoreState(email = email.trim(), isLoading = true)
        val response = repository().requestOtp(email.trim())
        mutable.update { it.copy(otpSent = true, devOtpHint = response.dev_otp_hint) }
    }

    private fun login(request: suspend () -> AuthTokens) = action {
        if (state.value.isAuthenticated) return@action
        val response = request()
        val user = try {
            val user = checkNotNull(response.user) { "Missing account profile" }
            storage.store.transaction {
                check(storage.userId()?.let { it == user.id } != false) { "Use a separate database per account" }
                save(user, Clock.System.now().toEpochMilliseconds())
            }
            user
        } catch (failure: Exception) {
            // The API has already persisted credentials. Never pair them with a different cache.
            currentCoroutineContext().ensureActive()
            signOut()
            throw failure
        }
        publishSession(user)
        bootstrap()
    }

    fun verifyOtp(email: String, code: String) = login {
        repository().verifyOtp(email.trim(), code.trim(), deviceId)
    }

    fun signInWithGoogle(idToken: String) = login {
        check(allowDevAuth || !idToken.startsWith("dev:")) { "Development sign-in is disabled" }
        repository().authGoogle(idToken, deviceId)
    }

    fun devQuickSignIn(email: String, displayName: String) =
        signInWithGoogle("dev:${email.trim()}:${displayName.trim()}")

    fun completeOnboarding(displayName: String, handle: String) = action {
        setUser(repository().updateProfile(UpdateProfileRequest(handle.trim(), displayName.trim())))
    }

    internal fun sessionExpired() = action {
        if (tokens.read() == null) signOut()
    }

    private suspend fun signOut() {
        mutable.value = AuthStoreState(isLoading = true)
        reset()
    }

    fun logout() = action { signOut() }
    fun clearError() = mutable.update { it.copy(errorMessage = null) }
}
