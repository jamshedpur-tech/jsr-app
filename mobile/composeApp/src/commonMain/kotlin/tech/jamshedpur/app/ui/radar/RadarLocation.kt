package tech.jamshedpur.app.ui.radar

import androidx.compose.runtime.Immutable

/**
 * One device position in WGS84 degrees.
 *
 * @property accuracyM horizontal accuracy radius in metres.
 * @property precise false for an approximate (coarse) grant, which can be off by about 2 km.
 */
@Immutable
data class GeoFix(
    val lat: Double,
    val lng: Double,
    val accuracyM: Float,
    val precise: Boolean,
)

/** Result of one [OneShotLocation.current] call. */
sealed interface LocationOutcome {
    data class Fix(val fix: GeoFix) : LocationOutcome
    data object PermissionDenied : LocationOutcome
    data object ProvidersOff : LocationOutcome
    data object Unavailable : LocationOutcome

    /** The app was paused or the caller left Radar before a fix arrived. */
    data object Cancelled : LocationOutcome
}

/**
 * Asks for a single position fix, only when the user taps "My location" or "Use my location".
 * Implementations request the runtime permission themselves and must stop the provider when the
 * calling coroutine is cancelled. Coordinates stay on the device unless the user posts a pin.
 */
fun interface OneShotLocation {
    suspend fun current(): LocationOutcome
}

/** Short user-facing message for a failed outcome, or null when nothing should be shown. */
internal fun LocationOutcome.failureMessage(): String? = when (this) {
    is LocationOutcome.Fix, LocationOutcome.Cancelled -> null
    LocationOutcome.PermissionDenied -> "Location permission is off for jamshedpur.tech"
    LocationOutcome.ProvidersOff -> "Turn on location to find your position"
    LocationOutcome.Unavailable -> "Couldn't get a location fix. Try again near a window."
}
