package tech.jamshedpur.app.ui.members

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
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
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Button
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import jsr.v1.CommunityMember
import tech.jamshedpur.app.ui.theme.BadgeLabel
import tech.jamshedpur.app.ui.theme.DangerCoral
import tech.jamshedpur.app.ui.theme.ElectricCyan
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledAvatar
import tech.jamshedpur.app.ui.theme.OledIconButton
import tech.jamshedpur.app.ui.theme.PillShape
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SuccessEmerald
import tech.jamshedpur.app.ui.theme.SurfaceObsidian
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.WarningGold
import tech.jamshedpur.app.ui.theme.Xs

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
                        Modifier.fillMaxWidth().padding(start = Lg, end = Sm, top = Sm),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text("Members", Modifier.weight(1f), style = ScreenTitle, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        OledIconButton(JsrIcons.Close, "Close members", onDismissRequest)
                    }
                    LazyColumn(contentPadding = PaddingValues(bottom = Lg)) {
                        memberSection("ONLINE", online, ElectricCyan, onViewMember, onReportMember)
                        memberSection("OFFLINE", offline, TextSecondary, onViewMember, onReportMember)
                    }
                }
            }
        }
    }
}

private fun LazyListScope.memberSection(
    label: String,
    members: List<CommunityMember>,
    accent: Color,
    onView: (CommunityMember) -> Unit,
    onReport: (CommunityMember) -> Unit,
) {
    item(label, "section") {
        Text(
            "$label — ${members.size}", Modifier.padding(Lg, Md), style = BadgeLabel,
            color = accent, maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
    }
    items(members, key = { it.user_id }, contentType = { "member" }) { member ->
        Row(
            Modifier.fillMaxWidth().heightIn(min = MinTouchTarget).padding(end = Sm),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                Modifier.weight(1f).clickable(role = Role.Button, onClickLabel = "View member") { onView(member) }
                    .heightIn(min = MinTouchTarget).padding(start = Lg, end = Sm, top = Sm, bottom = Sm),
                horizontalArrangement = Arrangement.spacedBy(Md),
            ) {
                Box {
                    OledAvatar(member.display_name.take(2).uppercase(), online = member.online)
                    if (member.online) {
                        Spacer(
                            Modifier.align(Alignment.BottomEnd).size(14.dp)
                                .background(ElectricCyan, CircleShape).border(2.dp, SurfaceObsidian, CircleShape),
                        )
                    }
                }
                Column(Modifier.weight(1f)) {
                    Text(member.display_name, style = MessageAuthor, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text(
                        "@${member.handle}", style = MaterialTheme.typography.bodyMedium, color = TextSecondary,
                        maxLines = 1, overflow = TextOverflow.Ellipsis,
                    )
                    MemberBadges(member.verified_badge, member.role_bits)
                }
            }
            OledIconButton(JsrIcons.ShieldFlag, "Report @${member.handle}", { onReport(member) }, tint = TextSecondary)
        }
    }
}

// Matches backend/pkg/rbac. Admin includes the moderator permissions.
private const val PERM_ADMIN = 1L shl 7
private const val PERM_BAN = 1L shl 6

@Composable
internal fun MemberBadges(verified: Int, roles: Long = 0L) {
    FlowRow(horizontalArrangement = Arrangement.spacedBy(Xs)) {
        if (verified and 1 != 0) MemberBadge("Local", SuccessEmerald)
        if (verified and 2 != 0) MemberBadge("College", MoltenAmber)
        if (verified and 4 != 0) MemberBadge("Dev", ElectricCyan)
        when {
            roles and PERM_ADMIN != 0L -> MemberBadge("Admin", DangerCoral)
            roles and PERM_BAN != 0L -> MemberBadge("Mod", WarningGold)
        }
    }
}

@Composable
private fun MemberBadge(label: String, accent: Color) {
    Row(
        Modifier.padding(top = Xs).background(accent.copy(alpha = .14f), PillShape).padding(Sm, Xs),
        horizontalArrangement = Arrangement.spacedBy(Xs),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(JsrIcons.VerifiedBadge, null, Modifier.size(Lg), tint = accent)
        Text(label, color = accent, style = BadgeLabel, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}
