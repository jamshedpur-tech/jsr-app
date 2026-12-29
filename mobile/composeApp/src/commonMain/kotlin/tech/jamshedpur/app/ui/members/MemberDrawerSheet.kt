package tech.jamshedpur.app.ui.members

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import jsr.v1.CommunityMember
import tech.jamshedpur.app.ui.shell.initialsOf
import tech.jamshedpur.app.ui.theme.ChannelHeader
import tech.jamshedpur.app.ui.theme.DangerCoral
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.OledAvatar
import tech.jamshedpur.app.ui.theme.OledIconButton
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SupportingText
import tech.jamshedpur.app.ui.theme.SurfaceObsidian
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextMuted
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.Xs

private val MemberAvatarSize = 36.dp

/** 11 / 16 Medium, +0.06em, uppercase. Section headers such as "ONLINE — 12". */
private val SectionLabel = SupportingText.copy(
    fontSize = 11.sp,
    lineHeight = (16f / 11f).em,
    fontWeight = FontWeight.Medium,
    letterSpacing = 0.06.em,
)

/** 12sp muted role word, never coloured. */
private val RoleLabel = SupportingText.copy(fontSize = 12.sp, lineHeight = (16f / 12f).em)

/**
 * Quiet member directory. Rows carry no inline actions: tapping a row calls [onViewMember],
 * whose profile dialog ([MemberProfileDialog]) offers Report. [onReportMember] is also
 * exposed as an accessibility action on each row so screen-reader users can report directly.
 */
@Composable
fun MemberDrawerSheet(
    members: List<CommunityMember>,
    onDismissRequest: () -> Unit,
    onViewMember: (CommunityMember) -> Unit,
    onReportMember: (CommunityMember) -> Unit,
) {
    val (online, offline) = remember(members) { members.partition { it.online } }
    Dialog(onDismissRequest, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.CenterEnd) {
            Spacer(Modifier.matchParentSize().clickable(onClickLabel = "Close members", onClick = onDismissRequest))
            Surface(
                modifier = Modifier.fillMaxHeight().widthIn(max = 440.dp).fillMaxWidth(.9f),
                color = SurfaceObsidian,
                contentColor = TextPrimary,
            ) {
                Column(Modifier.safeDrawingPadding()) {
                    Row(
                        Modifier.fillMaxWidth().padding(start = Lg, end = Xs, top = Sm, bottom = Sm),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(
                            "Members", Modifier.weight(1f).semantics { heading() },
                            style = ScreenTitle, color = TextPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis,
                        )
                        OledIconButton(JsrIcons.Close, "Close members", onDismissRequest, tint = TextSecondary)
                    }
                    HorizontalDivider(thickness = 1.dp, color = HairlineBorder)
                    LazyColumn(contentPadding = PaddingValues(top = Sm, bottom = Lg)) {
                        memberSection("ONLINE", online, onViewMember, onReportMember)
                        memberSection("OFFLINE", offline, onViewMember, onReportMember)
                    }
                }
            }
        }
    }
}

private fun LazyListScope.memberSection(
    label: String,
    members: List<CommunityMember>,
    onView: (CommunityMember) -> Unit,
    onReport: (CommunityMember) -> Unit,
) {
    item(label, "section") {
        Text(
            "$label — ${members.size}",
            Modifier.padding(start = Lg, end = Lg, top = Lg, bottom = Xs).semantics { heading() },
            style = SectionLabel, color = TextMuted, maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
    }
    items(members, key = { it.user_id }, contentType = { "member" }) { member ->
        MemberRow(member, onView, onReport)
    }
}

@Composable
private fun MemberRow(
    member: CommunityMember,
    onView: (CommunityMember) -> Unit,
    onReport: (CommunityMember) -> Unit,
) {
    val role = roleLabel(member.role_bits)
    Row(
        Modifier.fillMaxWidth()
            .semantics {
                customActions = listOf(
                    CustomAccessibilityAction("Report ${member.display_name}") { onReport(member); true },
                )
            }
            .clickable(role = Role.Button, onClickLabel = "View member") { onView(member) }
            .heightIn(min = MinTouchTarget)
            .padding(horizontal = Lg, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(Md),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        // OledAvatar draws the only presence dot, ringed in the sheet colour.
        OledAvatar(
            initialsOf(member.display_name),
            size = MemberAvatarSize,
            online = member.online,
            seedKey = member.user_id.toString(),
            cutoutColor = SurfaceObsidian,
        )
        Row(
            Modifier.weight(1f),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                member.display_name, Modifier.weight(1f, fill = false),
                style = MessageAuthor, color = if (member.online) TextPrimary else TextSecondary,
                maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
            if (member.verified_badge != 0) {
                Icon(JsrIcons.VerifiedBadge, "Verified", Modifier.size(14.dp), tint = TextSecondary)
            }
        }
        if (role != null) {
            Text(role, style = RoleLabel, color = TextMuted, maxLines = 1)
        }
    }
}

/**
 * Member profile opened from a directory row. Report lives here, behind an explicit tap,
 * instead of as an icon on every row.
 */
@Composable
fun MemberProfileDialog(
    member: CommunityMember,
    onDismissRequest: () -> Unit,
    onReport: (CommunityMember) -> Unit,
) {
    AlertDialog(
        onDismissRequest = onDismissRequest,
        containerColor = SurfaceSlate,
        titleContentColor = TextPrimary,
        textContentColor = TextSecondary,
        title = {
            Row(horizontalArrangement = Arrangement.spacedBy(Md), verticalAlignment = Alignment.CenterVertically) {
                OledAvatar(
                    initialsOf(member.display_name),
                    size = 40.dp,
                    online = member.online,
                    seedKey = member.user_id.toString(),
                    cutoutColor = SurfaceSlate,
                )
                Text(member.display_name, style = ChannelHeader, maxLines = 2, overflow = TextOverflow.Ellipsis)
            }
        },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(Xs)) {
                val presence = if (member.online) "Online" else "Offline"
                Text(
                    publicHandle(member.handle)?.let { "$it · $presence" } ?: presence,
                    style = SupportingText, color = TextSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
                val details = listOfNotNull(verifiedSummary(member.verified_badge), roleLabel(member.role_bits))
                if (details.isNotEmpty()) {
                    Text(
                        details.joinToString(" · "), style = RoleLabel, color = TextMuted,
                        maxLines = 2, overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        },
        confirmButton = {
            TextButton(onDismissRequest, Modifier.heightIn(min = MinTouchTarget)) {
                Text("Close", color = TextPrimary, maxLines = 1)
            }
        },
        dismissButton = {
            TextButton({ onReport(member) }, Modifier.heightIn(min = MinTouchTarget)) {
                Text("Report", color = DangerCoral, maxLines = 1)
            }
        },
    )
}

/** True for server-assigned placeholder handles such as `u_1312279`, which are never shown. */
internal fun isGeneratedHandle(handle: String): Boolean =
    handle.startsWith("u_") && handle.length > 2 && handle.drop(2).all(Char::isDigit)

/** `@handle`, or null when the handle is blank or auto-generated. */
internal fun publicHandle(handle: String): String? =
    handle.takeIf { it.isNotBlank() && !isGeneratedHandle(it) }?.let { "@$it" }

// Matches backend/pkg/rbac. Admin includes the moderator permissions.
private const val PERM_ADMIN = 1L shl 7
private const val PERM_BAN = 1L shl 6

private fun roleLabel(roles: Long): String? = when {
    roles and PERM_ADMIN != 0L -> "Admin"
    roles and PERM_BAN != 0L -> "Mod"
    else -> null
}

/** One monochrome line such as "Local · College", or null without badges. Bits: local 1, college 2, dev 4. */
internal fun verifiedSummary(verified: Int): String? = listOfNotNull(
    "Local".takeIf { verified and 1 != 0 },
    "College".takeIf { verified and 2 != 0 },
    "Dev".takeIf { verified and 4 != 0 },
).takeIf { it.isNotEmpty() }?.joinToString(" · ")
