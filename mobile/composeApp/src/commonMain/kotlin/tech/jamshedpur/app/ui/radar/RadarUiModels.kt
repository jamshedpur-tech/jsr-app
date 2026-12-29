package tech.jamshedpur.app.ui.radar

import androidx.compose.runtime.Immutable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.compositeOver
import jsr.v1.MapPinCategory
import tech.jamshedpur.app.ui.shell.ConnectionStatus
import tech.jamshedpur.app.ui.theme.DangerCoral
import tech.jamshedpur.app.ui.theme.ElectricCyan
import tech.jamshedpur.app.ui.theme.ElectricCyanGlow
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.MoltenAmberGlow
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextSecondary

/**
 * Radar pin categories. Each one has its own colour and marker shape (see `markerShape` in
 * RadarScreen.kt), so colour is never the only cue: Events are an amber diamond, Traffic a coral
 * triangle, Tolls a grey square and Utilities a cyan circle.
 */
enum class RadarCategory(
    /** Singular name used in the drop-pin form, the detail pill and screen-reader text. */
    val label: String,
    /** Plural filter-chip name. */
    val chipLabel: String,
    val wire: MapPinCategory,
) {
    Events("Event", "Events", MapPinCategory.MAP_PIN_CATEGORY_EVENT),
    Traffic("Traffic advisory", "Traffic", MapPinCategory.MAP_PIN_CATEGORY_TRAFFIC_ADVISORY),
    Tolls("Toll / infrastructure", "Tolls", MapPinCategory.MAP_PIN_CATEGORY_TOLL_INFRA),
    Utilities("Utility alert", "Utilities", MapPinCategory.MAP_PIN_CATEGORY_UTILITY_ALERT),
    ;

    /** Outline, chip dot and pill text colour. */
    val accent: Color
        get() = when (this) {
            Events -> MoltenAmber
            Traffic -> DangerCoral
            Tolls -> TextSecondary
            Utilities -> ElectricCyan
        }

    /** Opaque glyph body, a tint of [accent] over SurfaceSlate. */
    val fill: Color
        get() = when (this) {
            Events -> MoltenAmberGlow.compositeOver(SurfaceSlate)
            Traffic -> DangerCoral.copy(alpha = 0.15f).compositeOver(SurfaceSlate)
            Tolls -> SurfaceSlate
            Utilities -> ElectricCyanGlow.compositeOver(SurfaceSlate)
        }

    /** Pill background in the detail sheet. */
    val tint: Color get() = accent.copy(alpha = 0.15f)

    /** Tolls/Infra pins are permanent landmarks that only platform moderators can post. */
    val isPermanent: Boolean get() = this == Tolls

    companion object {
        fun fromWire(category: MapPinCategory): RadarCategory? = entries.firstOrNull { it.wire == category }
    }
}

/** A pin as the Radar screen draws it. Counts already include the viewer's in-flight vote. */
@Immutable
data class RadarPinUi(
    val localId: Long,
    /** null until the server accepts the pin. Voting and reporting need it. */
    val serverId: Long?,
    val category: RadarCategory,
    val title: String,
    val description: String,
    val lat: Double,
    val lng: Double,
    val authorId: Long,
    val authorName: String,
    val createdAtMs: Long,
    /** 0 for permanent pins and for optimistic pins the server has not timed yet. */
    val expiresAtMs: Long,
    val permanent: Boolean = category.isPermanent,
    val confirmCount: Int = 0,
    val clearCount: Int = 0,
    /** -1, 0 or +1. */
    val myVote: Int = 0,
    val votePending: Boolean = false,
    val linkedCommunityId: Long? = null,
    val linkedChannelId: Long? = null,
    val linkedChannelName: String? = null,
    /** True when the linked channel's community is joined, so "Open #channel" can switch to it. */
    val linkedCommunityJoined: Boolean = false,
    val isOwn: Boolean = false,
    val isPending: Boolean = false,
    val isFailed: Boolean = false,
) {
    val hasLinkedChannel: Boolean get() = linkedChannelId != null && linkedCommunityId != null
    val canVote: Boolean get() = !permanent && !isOwn && serverId != null
}

/** A public community channel that a new pin may link to. */
@Immutable
data class RadarChannelOption(
    val communityId: Long,
    val channelId: Long,
    val channelName: String,
    val communityName: String,
)

/** What the drop-pin form submits. [endsAtMs] is 0 when the server picks the expiry. */
@Immutable
data class RadarPinDraft(
    val category: RadarCategory,
    val title: String,
    val description: String,
    val lat: Double,
    val lng: Double,
    val linkedChannel: RadarChannelOption? = null,
    val endsAtMs: Long = 0L,
)

/**
 * Everything [RadarScreen] renders.
 *
 * @property pins pins matching [filter].
 * @property counts active pins per category, ignoring [filter], for the chip badges.
 * @property nowMs reference time for "12m ago" and expiry labels; the route ticks it every minute.
 * @property locationSeq bumped on every new fix so the camera recentres even on an identical fix.
 */
@Immutable
data class RadarUiState(
    val pins: List<RadarPinUi> = emptyList(),
    val counts: Map<RadarCategory, Int> = emptyMap(),
    val filter: RadarCategory? = null,
    val connectionStatus: ConnectionStatus = ConnectionStatus.Offline,
    val selectedPin: RadarPinUi? = null,
    val nowMs: Long = 0L,
    val isSyncing: Boolean = false,
    val isLocating: Boolean = false,
    val userLocation: GeoFix? = null,
    val locationSeq: Int = 0,
    val canPostInfra: Boolean = false,
    val linkableChannels: List<RadarChannelOption> = emptyList(),
) {
    val totalCount: Int get() = counts.values.sum()
}

/**
 * Radar callbacks. [onMenu] opens the channel drawer; when it is null (permanent navigation pane)
 * the top bar shows a back arrow that calls [onClose]. [onRequestLocation] null hides "My location"
 * and "Use my location" on devices without a location provider.
 */
class RadarActions(
    val onClose: () -> Unit = {},
    val onMenu: (() -> Unit)? = null,
    val onSelectFilter: (RadarCategory?) -> Unit = {},
    val onSelectPin: (localId: Long?) -> Unit = {},
    val onVote: (localId: Long, value: Int) -> Unit = { _, _ -> },
    val onOpenChannel: (communityId: Long, channelId: Long) -> Unit = { _, _ -> },
    val onDiscoverCommunity: (communityId: Long) -> Unit = {},
    val onDeletePin: (localId: Long) -> Unit = {},
    val onRetryPin: (localId: Long) -> Unit = {},
    val onReportPin: (RadarPinUi) -> Unit = {},
    val onDropPin: (RadarPinDraft) -> Unit = {},
    val onRequestLocation: (() -> Unit)? = null,
)

internal const val PinTitleMaxLength = 80
internal const val PinDescriptionMaxLength = 500

private const val MinuteMs = 60_000L
private const val HourMs = 60 * MinuteMs
private const val DayMs = 24 * HourMs

/** Server TTLs, see backend mappins/rules.go. The server stays authoritative. */
internal const val TrafficTtlMs = 90 * MinuteMs
internal const val UtilityDefaultTtlMs = 6 * HourMs

/** Event end choices offered by the drop-pin form, in hours from now. */
internal val EventDurationsH = listOf(1, 2, 3, 6, 12, 24)

/** Utility alert lifetimes in hours. 6 h is the server default and is sent as 0. */
internal val UtilityDurationsH = listOf(6, 12, 24)

/** Jamshedpur is on IST (UTC+05:30) all year, so clock labels need no time-zone database. */
private const val IstOffsetMs = (5 * 60 + 30) * MinuteMs

/** "14:30" in IST. */
internal fun formatClock(epochMs: Long): String {
    val minutes = (epochMs + IstOffsetMs).mod(DayMs) / MinuteMs
    val h = minutes / 60
    val m = minutes % 60
    return "${if (h < 10) "0" else ""}$h:${if (m < 10) "0" else ""}$m"
}

/** "just now", "12m ago", "3h ago", "2d ago". */
internal fun formatAgo(epochMs: Long, nowMs: Long): String {
    val elapsed = (nowMs - epochMs).coerceAtLeast(0)
    return when {
        elapsed < MinuteMs -> "just now"
        elapsed < HourMs -> "${elapsed / MinuteMs}m ago"
        elapsed < DayMs -> "${elapsed / HourMs}h ago"
        else -> "${elapsed / DayMs}d ago"
    }
}

/** Rounded-up lifetime: "45 min", "90 min", "6 h", "3 d". Minutes are kept up to 2 h. */
internal fun formatDuration(durationMs: Long): String {
    val ms = durationMs.coerceAtLeast(0)
    return when {
        ms <= 2 * HourMs -> "${(ms + MinuteMs - 1) / MinuteMs} min"
        ms < 2 * DayMs -> "${(ms + HourMs - 1) / HourMs} h"
        else -> "${(ms + DayMs - 1) / DayMs} d"
    }
}

/** "expires 14:30" within a day, "expires in 3 d" beyond, "" when the server has not timed it. */
internal fun formatExpiry(pin: RadarPinUi, nowMs: Long): String = when {
    pin.permanent -> "Permanent landmark"
    pin.expiresAtMs <= 0L -> ""
    pin.expiresAtMs - nowMs < DayMs -> "expires ${formatClock(pin.expiresAtMs)}"
    else -> "expires in ${formatDuration(pin.expiresAtMs - nowMs)}"
}

/** "12m ago · expires 14:30", or "Permanent landmark" for Tolls/Infra. */
internal fun pinMetaLine(pin: RadarPinUi, nowMs: Long): String {
    if (pin.permanent) return "Permanent landmark"
    val expiry = formatExpiry(pin, nowMs)
    val ago = formatAgo(pin.createdAtMs, nowMs)
    return if (expiry.isEmpty()) ago else "$ago · $expiry"
}

/** Live TTL text under the drop-pin form. [endsAtMs] 0 means the server default. */
internal fun ttlPreview(category: RadarCategory, endsAtMs: Long, nowMs: Long): String = when (category) {
    RadarCategory.Traffic -> "Auto-expires in ${formatDuration(TrafficTtlMs)}"
    RadarCategory.Utilities ->
        if (endsAtMs <= 0L) "Expires in ${formatDuration(UtilityDefaultTtlMs)}"
        else "Expires in ${formatDuration(endsAtMs - nowMs)} (${formatClock(endsAtMs)})"
    RadarCategory.Events ->
        if (endsAtMs <= 0L) "Pick when the event ends"
        else "Ends at ${formatClock(endsAtMs)} · expires in ${formatDuration(endsAtMs - nowMs)}"
    RadarCategory.Tolls -> "Permanent landmark · never expires"
}

/** Screen-reader label for a marker, e.g. "Traffic advisory: Sakchi roundabout, 4 still active, expires 14:30". */
internal fun pinAccessibilityLabel(pin: RadarPinUi, nowMs: Long): String = buildString {
    append(pin.category.label).append(": ").append(pin.title)
    if (!pin.permanent) append(", ").append(pin.confirmCount).append(" still active")
    val expiry = formatExpiry(pin, nowMs)
    if (expiry.isNotEmpty()) append(", ").append(expiry)
}

/** "22.8046, 86.2029". */
internal fun formatCoordinates(lat: Double, lng: Double): String = "${fixed4(lat)}, ${fixed4(lng)}"

private fun fixed4(value: Double): String {
    val scaled = kotlin.math.round(value * 10_000).toLong()
    val sign = if (scaled < 0) "-" else ""
    val abs = kotlin.math.abs(scaled)
    val fraction = (abs % 10_000).toString().padStart(4, '0')
    return "$sign${abs / 10_000}.$fraction"
}
