package tech.jamshedpur.app.location

import android.Manifest
import android.annotation.SuppressLint
import android.content.pm.PackageManager
import android.location.Location
import android.location.LocationListener
import android.location.LocationManager
import android.os.Build
import android.os.Bundle
import android.os.CancellationSignal
import android.os.Looper
import android.os.SystemClock
import androidx.activity.ComponentActivity
import androidx.activity.result.contract.ActivityResultContracts
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.withResumed
import kotlin.coroutines.resume
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import tech.jamshedpur.app.ui.radar.GeoFix
import tech.jamshedpur.app.ui.radar.LocationOutcome
import tech.jamshedpur.app.ui.radar.OneShotLocation

/**
 * One position fix from the platform [LocationManager], with no Google Play Services.
 *
 * - Asks for location permission only when called (the user tapped "My location"). On API 31+
 *   the system dialog lets the user pick approximate location, which is enough for the map.
 * - Providers in order: FUSED (AOSP, API 31+), NETWORK, then GPS only when FINE is granted
 *   (GPS with only COARSE throws SecurityException). PASSIVE is used only to reuse a recent fix.
 * - API 30+ uses `getCurrentLocation`; API 24-29 uses `requestSingleUpdate` with a listener that
 *   overrides `onStatusChanged`, which has no default implementation before API 30.
 * - The request stops on the activity's ON_PAUSE and when the calling coroutine is cancelled
 *   (timeout, or the user leaving Radar), so the radio never stays on in the background.
 *
 * Construct it as an activity field: [ComponentActivity.registerForActivityResult] must run
 * before the activity is STARTED.
 */
// Dispatches permissions directly through ComponentActivity, without FragmentActivity.
@SuppressLint("InvalidFragmentVersionForActivityResult")
class AndroidOneShotLocation(private val activity: ComponentActivity) : OneShotLocation {
    private var grant: CompletableDeferred<Map<String, Boolean>>? = null
    private val launcher = activity.registerForActivityResult(
        ActivityResultContracts.RequestMultiplePermissions(),
    ) { result ->
        grant?.complete(result)
        grant = null
    }

    private fun granted(permission: String) =
        activity.checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED

    override suspend fun current(): LocationOutcome = withContext(Dispatchers.Main.immediate) {
        if (!granted(COARSE) && !granted(FINE)) {
            val pending = CompletableDeferred<Map<String, Boolean>>()
            grant?.cancel()
            grant = pending
            launcher.launch(arrayOf(FINE, COARSE))
            // A dismissed dialog returns an empty map.
            if (pending.await().values.none { it }) return@withContext LocationOutcome.PermissionDenied
        }
        // The permission dialog paused the activity. Start only once resumed, so an ON_PAUSE
        // during the request really means the user left.
        activity.lifecycle.withResumed {}

        val manager = activity.getSystemService(LocationManager::class.java)
            ?: return@withContext LocationOutcome.Unavailable
        val fine = granted(FINE)
        val providers = enabledProviders(manager, fine)
        if (providers.isEmpty()) return@withContext LocationOutcome.ProvidersOff
        recentFix(manager, providers)?.let { return@withContext LocationOutcome.Fix(it.toGeoFix(fine)) }

        for (provider in providers) {
            val timeoutMs = if (provider == LocationManager.GPS_PROVIDER) GPS_TIMEOUT_MS else NETWORK_TIMEOUT_MS
            when (val shot = withTimeoutOrNull(timeoutMs) { singleFix(manager, provider) }) {
                Shot.Paused -> return@withContext LocationOutcome.Cancelled
                is Shot.Got -> shot.location?.let { return@withContext LocationOutcome.Fix(it.toGeoFix(fine)) }
                null -> Unit // Timed out; try the next provider.
            }
        }
        LocationOutcome.Unavailable
    }

    private fun enabledProviders(manager: LocationManager, fine: Boolean): List<String> = buildList {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) add(LocationManager.FUSED_PROVIDER)
        add(LocationManager.NETWORK_PROVIDER)
        if (fine) add(LocationManager.GPS_PROVIDER)
    }.filter { runCatching { manager.isProviderEnabled(it) }.getOrDefault(false) }

    /** A cached fix under 2 minutes old and within 200 m, so a second tap answers instantly. */
    @SuppressLint("MissingPermission") // Callers check COARSE or FINE first.
    private fun recentFix(manager: LocationManager, providers: List<String>): Location? {
        val now = SystemClock.elapsedRealtimeNanos()
        return (providers + LocationManager.PASSIVE_PROVIDER)
            .mapNotNull { provider -> runCatching { manager.getLastKnownLocation(provider) }.getOrNull() }
            .filter { now - it.elapsedRealtimeNanos <= RECENT_FIX_MAX_AGE_NS && it.hasAccuracy() && it.accuracy <= RECENT_FIX_MAX_ACCURACY_M }
            .maxByOrNull { it.elapsedRealtimeNanos }
    }

    @SuppressLint("MissingPermission") // Callers check COARSE or FINE first; GPS only with FINE.
    private suspend fun singleFix(manager: LocationManager, provider: String): Shot =
        suspendCancellableCoroutine { cont ->
            val lifecycle = activity.lifecycle
            var stopRequest: () -> Unit = {}
            lateinit var pauseObserver: LifecycleEventObserver
            fun finish(result: Shot) {
                lifecycle.removeObserver(pauseObserver)
                if (cont.isActive) cont.resume(result)
            }
            pauseObserver = LifecycleEventObserver { _, event ->
                if (event == Lifecycle.Event.ON_PAUSE) {
                    stopRequest()
                    finish(Shot.Paused)
                }
            }

            try {
                startRequest(manager, provider, onStop = { stopRequest = it }) { location ->
                    stopRequest()
                    finish(Shot.Got(location))
                }
            } catch (_: IllegalArgumentException) {
                // The provider vanished between the enabled check and the request.
                cont.resume(Shot.Got(null))
                return@suspendCancellableCoroutine
            } catch (_: SecurityException) {
                // Permission revoked between the check and the request.
                cont.resume(Shot.Got(null))
                return@suspendCancellableCoroutine
            }
            lifecycle.addObserver(pauseObserver)
            cont.invokeOnCancellation {
                activity.runOnUiThread {
                    stopRequest()
                    lifecycle.removeObserver(pauseObserver)
                }
            }
        }

    /**
     * Starts one request on the main thread. [onStop] receives the function that cancels it;
     * [onResult] gets the fix, or null when the provider had none or was turned off.
     */
    @SuppressLint("MissingPermission")
    private fun startRequest(
        manager: LocationManager,
        provider: String,
        onStop: (() -> Unit) -> Unit,
        onResult: (Location?) -> Unit,
    ) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            val signal = CancellationSignal()
            onStop { signal.cancel() }
            manager.getCurrentLocation(provider, signal, activity.mainExecutor) { location -> onResult(location) }
        } else {
            val listener = object : LocationListener {
                override fun onLocationChanged(location: Location) = onResult(location)

                override fun onProviderDisabled(provider: String) = onResult(null)

                override fun onProviderEnabled(provider: String) = Unit

                // No default implementation before API 30: omitting it throws AbstractMethodError.
                @Deprecated("Deprecated in Java")
                override fun onStatusChanged(provider: String?, status: Int, extras: Bundle?) = Unit
            }
            onStop { manager.removeUpdates(listener) }
            @Suppress("DEPRECATION")
            manager.requestSingleUpdate(provider, listener, Looper.getMainLooper())
        }
    }

    private sealed interface Shot {
        class Got(val location: Location?) : Shot
        data object Paused : Shot
    }

    private fun Location.toGeoFix(fine: Boolean) = GeoFix(
        lat = latitude,
        lng = longitude,
        accuracyM = if (hasAccuracy()) accuracy else COARSE_ACCURACY_M,
        precise = fine,
    )

    private companion object {
        const val COARSE = Manifest.permission.ACCESS_COARSE_LOCATION
        const val FINE = Manifest.permission.ACCESS_FINE_LOCATION
        const val NETWORK_TIMEOUT_MS = 10_000L
        const val GPS_TIMEOUT_MS = 20_000L
        const val RECENT_FIX_MAX_AGE_NS = 2 * 60 * 1_000_000_000L
        const val RECENT_FIX_MAX_ACCURACY_M = 200f

        /** Reported when a provider gives no accuracy; matches Android's approximate grant. */
        const val COARSE_ACCURACY_M = 2_000f
    }
}
