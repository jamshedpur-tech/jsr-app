package tech.jamshedpur.app

import android.app.Application
import android.content.Intent
import android.net.Uri
import androidx.lifecycle.ProcessLifecycleOwner
import com.google.firebase.FirebaseApp
import com.google.firebase.messaging.FirebaseMessaging
import java.util.UUID
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import tech.jamshedpur.app.media.observeUploads
import tech.jamshedpur.app.push.PushRegistrationWorker
import tech.jamshedpur.shared.db.DatabaseDriverFactory
import tech.jamshedpur.shared.state.JsrAppContainer

class JsrApplication : Application() {
    private val defaultTokens by lazy { DataStoreTokenStorage(this) }
    val tokens get() = container?.tokenStorage as? DataStoreTokenStorage ?: defaultTokens
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val startup = Mutex()
    var warmed = false
        private set
    @Volatile
    var container: JsrAppContainer? = null
        private set

    // Constructing the container restores the session and starts WS. Only UI launches may do this.
    suspend fun open(intent: Intent): JsrAppContainer = startup.withLock {
        container?.let { return it }
        val api = endpoint(intent, "JSR_API_URL", BuildConfig.API_BASE_URL, "http", "https")
        val ws = endpoint(intent, "JSR_WS_URL", BuildConfig.WS_BASE_URL, "ws", "wss")
        // A debug intent must never forward an existing session or cache to a different host.
        val profile = if (api == BuildConfig.API_BASE_URL && ws == BuildConfig.WS_BASE_URL) ""
            else UUID.nameUUIDFromBytes("$api\n$ws".toByteArray()).toString()
        val storage = if (profile.isEmpty()) defaultTokens else DataStoreTokenStorage(this, profile)
        val app = JsrAppContainer(
            driverFactory = DatabaseDriverFactory(this, "jsr$profile.db"),
            tokenStorage = storage,
            deviceId = storage.deviceId(),
            baseUrl = api,
            wsUrl = if (Uri.parse(ws).path.isNullOrEmpty()) "$ws/ws" else ws,
            allowDevAuth = BuildConfig.DEBUG,
        )
        container = app
        warmed = true
        ProcessLifecycleOwner.get().lifecycle.addObserver(WsLifecycleObserver(app))
        scope.launch { observeUploads(app.localStore, storage) }
        if (FirebaseApp.initializeApp(this) != null) {
            scope.launch {
                app.authStore.state.map { it.isAuthenticated }.distinctUntilChanged().collect { signedIn ->
                    if (signedIn) FirebaseMessaging.getInstance().token.addOnSuccessListener {
                        PushRegistrationWorker.enqueue(this@JsrApplication, it)
                    }
                }
            }
        }
        app
    }

    private fun endpoint(intent: Intent, key: String, default: String, vararg schemes: String): String {
        if (!BuildConfig.DEBUG) return default
        val value = intent.getStringExtra(key)?.trimEnd('/') ?: return default
        val uri = Uri.parse(value)
        return if (uri.scheme in schemes && !uri.host.isNullOrBlank()) value else default
    }
}
