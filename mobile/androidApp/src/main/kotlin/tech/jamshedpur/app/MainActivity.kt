package tech.jamshedpur.app

import android.Manifest
import android.annotation.SuppressLint
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Color
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.provider.OpenableColumns
import androidx.activity.ComponentActivity
import androidx.activity.OnBackPressedCallback
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.splashscreen.SplashScreen.Companion.installSplashScreen
import androidx.lifecycle.lifecycleScope
import com.google.firebase.FirebaseApp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import tech.jamshedpur.app.location.AndroidOneShotLocation
import tech.jamshedpur.shared.state.JsrAppContainer

// This activity dispatches results directly through ComponentActivity, without FragmentActivity.
@SuppressLint("InvalidFragmentVersionForActivityResult")
class MainActivity : ComponentActivity() {
    private val app get() = application as JsrApplication
    private var navigation: Job? = null
    private var onPicked: ((String, String, Long) -> Unit)? = null
    private val permission = registerForActivityResult(ActivityResultContracts.RequestPermission()) {}
    private val picker = registerForActivityResult(ActivityResultContracts.PickVisualMedia()) { uri ->
        val callback = onPicked
        onPicked = null
        if (uri != null && callback != null) queueImage(uri, callback)
    }
    private val location = AndroidOneShotLocation(this)

    // Enabled only while Jamshedpur Radar is open, so system back closes Radar before the app.
    private var radarBack: (() -> Unit)? = null
    private val radarBackCallback = object : OnBackPressedCallback(false) {
        override fun handleOnBackPressed() {
            radarBack?.invoke()
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        val splash = installSplashScreen()
        super.onCreate(savedInstanceState)
        enableEdgeToEdge(SystemBarStyle.dark(Color.BLACK), SystemBarStyle.dark(Color.BLACK))
        val warm = savedInstanceState != null || app.warmed ||
            (BuildConfig.DEBUG && intent.getBooleanExtra("JSR_SKIP_INTRO", false))
        splash.setKeepOnScreenCondition { app.container == null }
        onBackPressedDispatcher.addCallback(this, radarBackCallback)
        lifecycleScope.launch {
            val container = app.open(intent)
            setContent {
                JsrApp(
                    container = container,
                    skipIntroInitially = warm,
                    showDevQuickLogin = BuildConfig.DEBUG || BuildConfig.STAGING_AUTH,
                    mediaBaseUrl = BuildConfig.MEDIA_BASE_URL,
                    tileBaseUrl = BuildConfig.TILE_BASE_URL,
                    location = location,
                    onRegisterBackHandler = { handler ->
                        radarBack = handler
                        radarBackCallback.isEnabled = handler != null
                    },
                    onPickImageAttachment = { callback ->
                        onPicked = callback
                        picker.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly))
                    },
                )
            }
            if (savedInstanceState == null) openChannel(intent, container)
            if (Build.VERSION.SDK_INT >= 33 && FirebaseApp.getApps(this@MainActivity).isNotEmpty() &&
                checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
            ) {
                container.authStore.state.first { it.isAuthenticated }
                permission.launch(Manifest.permission.POST_NOTIFICATIONS)
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        app.container?.let { openChannel(intent, it) }
    }

    private fun openChannel(intent: Intent, container: JsrAppContainer) {
        val channel = intent.getLongExtra("channel_id", 0)
        if (channel <= 0) return
        navigation?.cancel()
        navigation = lifecycleScope.launch {
            withTimeoutOrNull(15_000) {
                container.authStore.state.first { it.isAuthenticated }
                val workspace = container.workspaceStore
                val community = intent.getLongExtra("community_id", 0)
                if (community > 0) {
                    workspace.state.first { state -> state.communities.any { it.id == community } }
                    workspace.selectCommunity(community)
                }
                workspace.state.first { state -> state.channels.any { it.id == channel } }
                workspace.selectChannel(channel)
            }
        }
    }

    private fun queueImage(uri: Uri, callback: (String, String, Long) -> Unit) {
        lifecycleScope.launch {
            val (name, size) = withContext(Dispatchers.IO) {
                try {
                    contentResolver.takePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION)
                } catch (_: SecurityException) {
                    // Some picker providers only grant temporary read access.
                }
                val columns = arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE)
                runCatching {
                    contentResolver.query(uri, columns, null, null, null)?.use {
                        if (it.moveToFirst()) (it.getString(0) ?: "image") to it.getLong(1) else null
                    }
                }.getOrNull() ?: ("image" to 0L)
            }
            // Compose creates the durable QUEUED row. Use the encoded extension for its MIME type.
            callback(uri.toString(), name.substringBeforeLast('.') + ".webp", size)
        }
    }
}
