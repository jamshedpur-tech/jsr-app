package tech.jamshedpur.app.ui.shell

import androidx.compose.runtime.Immutable

/** Rail entry for one joined community. Counts are already aggregated across its channels. */
@Immutable
data class CommunityUi(
    val id: Long,
    val slug: String,
    val name: String,
    val description: String,
    val iconInitials: String,
    val inviteCode: String,
    val category: String,
    val memberCount: Int,
    val unreadCount: Int = 0,
    val mentionCount: Int = 0,
) {
    val hasUnread: Boolean get() = unreadCount > 0 || mentionCount > 0
}

@Immutable
data class ChannelUi(
    val id: Long,
    val communityId: Long,
    val name: String,
    val topic: String,
    val isAnnouncement: Boolean,
    val slowmodeSec: Int = 0,
    val unreadCount: Int = 0,
    val mentionCount: Int = 0,
) {
    val hasUnread: Boolean get() = unreadCount > 0 || mentionCount > 0
}

/** Live WebSocket state shown by the footer dot. */
enum class ConnectionStatus { Online, Connecting, Offline }

/**
 * Everything the navigation shell renders. [channels] belong to [selectedCommunityId].
 * [isOnline] drives the user's presence ring; [connectionStatus] drives the socket dot
 * and defaults from [isOnline] when the caller has no reconnecting state to report.
 */
@Immutable
data class ShellUiState(
    val communities: List<CommunityUi> = emptyList(),
    val selectedCommunityId: Long? = null,
    val channels: List<ChannelUi> = emptyList(),
    val selectedChannelId: Long? = null,
    val currentUserHandle: String = "",
    val currentUserDisplayName: String = "",
    val connectionLabel: String = "",
    val isOnline: Boolean = false,
    val connectionStatus: ConnectionStatus =
        if (isOnline) ConnectionStatus.Online else ConnectionStatus.Offline,
) {
    val selectedCommunity: CommunityUi?
        get() = communities.firstOrNull { it.id == selectedCommunityId }

    val currentUserInitials: String
        get() = initialsOf(currentUserDisplayName.ifBlank { currentUserHandle })
}

/** Payload for `CreateCommunityRequest`. */
@Immutable
data class CreateCommunityDraft(
    val name: String,
    val slug: String,
    val description: String,
    val category: String,
    val isPublic: Boolean,
)

internal const val CommunityNameMaxLength = 48
internal const val CommunityDescriptionMaxLength = 160
internal const val InviteCodeMaxLength = 32
internal const val InviteCodeMinLength = 4
private const val SlugMaxLength = 32

/** Up to two uppercase initials, e.g. "Steel City Makers" -> "SC". */
internal fun initialsOf(name: String): String =
    name.trim()
        .split(' ', '-', '_')
        .filter { it.isNotEmpty() }
        .take(2)
        .joinToString("") { it.takeCodePoints(1).uppercase() }

internal fun String.takeCodePoints(count: Int): String {
    var end = 0
    repeat(count) {
        if (end == length) return this
        if (this[end].isHighSurrogate() && getOrNull(end + 1)?.isLowSurrogate() == true) {
            end++
        }
        end++
    }
    return substring(0, end)
}

/** Lowercase ASCII slug with single dashes, e.g. "NIT Jamshedpur Devs" -> "nit-jamshedpur-devs". */
internal fun slugify(name: String): String {
    val out = StringBuilder()
    for (ch in name.lowercase()) {
        when (ch) {
            in 'a'..'z', in '0'..'9' -> out.append(ch)
            else -> if (out.isNotEmpty() && out.last() != '-') out.append('-')
        }
        if (out.length >= SlugMaxLength) break
    }
    return out.toString().trim('-')
}

/** Accepts a bare code or a pasted invite link and keeps uppercase ASCII letters and digits. */
internal fun normalizeInviteCode(raw: String): String =
    raw.trim()
        .substringAfterLast('/')
        .uppercase()
        .filter { it in 'A'..'Z' || it in '0'..'9' }
        .take(InviteCodeMaxLength)

internal fun formatBadgeCount(count: Int): String = if (count > 99) "99+" else count.toString()

/** 950 -> "950", 1234 -> "1.2k", 2_000_000 -> "2m". */
internal fun formatCompactCount(count: Int): String {
    fun scaled(value: Int, unit: Int, suffix: String): String {
        val tenths = value / (unit / 10)
        val whole = tenths / 10
        val fraction = tenths % 10
        return if (fraction == 0 || whole >= 100) "$whole$suffix" else "$whole.$fraction$suffix"
    }
    return when {
        count < 1_000 -> count.coerceAtLeast(0).toString()
        count < 1_000_000 -> scaled(count, 1_000, "k")
        else -> scaled(count, 1_000_000, "m")
    }
}

/** 5 -> "5s", 120 -> "2m", 3600 -> "1h". */
internal fun formatSlowmode(seconds: Int): String = when {
    seconds < 60 -> "${seconds}s"
    seconds < 3_600 -> "${seconds / 60}m"
    else -> "${seconds / 3_600}h"
}
