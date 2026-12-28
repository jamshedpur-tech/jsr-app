package tech.jamshedpur.app.ui.profile

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import jsr.v1.UpdateProfileRequest
import jsr.v1.UserProfile
import tech.jamshedpur.app.ui.members.MemberBadges
import tech.jamshedpur.app.ui.theme.BadgeLabel
import tech.jamshedpur.app.ui.theme.ButtonLabel
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.CardShape
import tech.jamshedpur.app.ui.theme.ChannelHeader
import tech.jamshedpur.app.ui.theme.DangerCoral
import tech.jamshedpur.app.ui.theme.ElectricCyan
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledAvatar
import tech.jamshedpur.app.ui.theme.OledCard
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.PillShape
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.TimestampMono
import tech.jamshedpur.app.ui.theme.Xs

enum class ConnectionState { LIVE, CONNECTING, OFFLINE }

data class ConnectionDiagnostics(
    val state: ConnectionState,
    val roundTripMs: Long?,
    val syncStatus: String,
)

private val validHandle = Regex("[a-z0-9_]{3,24}")

@Composable
fun ProfileSettingsScreen(
    profile: UserProfile,
    diagnostics: ConnectionDiagnostics,
    notificationsMuted: Boolean,
    onSave: (UpdateProfileRequest) -> Unit,
    onMuteChange: (Boolean) -> Unit,
    onSignOut: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Column(
        modifier.fillMaxSize().background(CanvasBlack).imePadding()
            .verticalScroll(rememberScrollState()).padding(Lg),
        verticalArrangement = Arrangement.spacedBy(Lg),
    ) {
        Text("Profile & settings", style = ScreenTitle, color = TextPrimary)
        ProfileCard(profile, onSave)
        DiagnosticsCard(diagnostics)
        OledCard(Modifier.fillMaxWidth()) {
            Row(
                Modifier.fillMaxWidth().toggleable(notificationsMuted, role = Role.Switch, onValueChange = onMuteChange)
                    .heightIn(min = MinTouchTarget),
                horizontalArrangement = Arrangement.spacedBy(Sm),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text("Mute notifications", Modifier.weight(1f), style = MessageAuthor)
                Switch(checked = notificationsMuted, onCheckedChange = null)
            }
            Text(
                "True black · OLED", Modifier.padding(top = Sm).background(CanvasBlack, PillShape).padding(Md, Sm),
                color = TextPrimary, style = BadgeLabel, maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
        }
        Button(
            onClick = onSignOut,
            modifier = Modifier.fillMaxWidth().heightIn(min = MinTouchTarget),
            shape = CardShape,
            colors = ButtonDefaults.buttonColors(containerColor = DangerCoral, contentColor = CanvasBlack),
        ) {
            Icon(JsrIcons.Logout, null)
            Spacer(Modifier.width(Sm))
            Text("Sign Out", style = ButtonLabel, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun ProfileCard(profile: UserProfile, onSave: (UpdateProfileRequest) -> Unit) {
    var name by rememberSaveable(profile.id, profile.display_name) { mutableStateOf(profile.display_name) }
    var handle by rememberSaveable(profile.id, profile.handle) { mutableStateOf(profile.handle) }
    val trimmedName = name.trim()
    val nameValid = trimmedName.length in 1..40
    val handleValid = validHandle.matches(handle)
    val changed = trimmedName != profile.display_name || handle != profile.handle

    OledCard(Modifier.fillMaxWidth()) {
        Row(horizontalArrangement = Arrangement.spacedBy(Md), verticalAlignment = Alignment.CenterVertically) {
            OledAvatar(profile.display_name.take(2).uppercase(), size = 56.dp)
            Column(Modifier.weight(1f)) {
                Text(profile.display_name, style = ChannelHeader, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text("@${profile.handle}", color = TextSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        Text(
            profile.email, Modifier.padding(vertical = Sm), color = TextSecondary,
            style = MaterialTheme.typography.bodyMedium, maxLines = 2, overflow = TextOverflow.Ellipsis,
        )
        MemberBadges(profile.verified_badge)
        OutlinedTextField(
            name, { name = it }, Modifier.fillMaxWidth().padding(top = Md),
            label = { Text("Display name", maxLines = 1, overflow = TextOverflow.Ellipsis) },
            singleLine = true, isError = !nameValid,
        )
        if (!nameValid) Text("Use 1–40 characters.", color = DangerCoral, style = BadgeLabel)
        OutlinedTextField(
            handle, { handle = it.removePrefix("@") }, Modifier.fillMaxWidth().padding(top = Sm),
            label = { Text("Handle", maxLines = 1, overflow = TextOverflow.Ellipsis) },
            prefix = { Text("@", maxLines = 1, overflow = TextOverflow.Ellipsis) },
            singleLine = true, isError = !handleValid,
        )
        if (!handleValid) {
            Text("Use 3–24 lowercase letters, digits or underscores.", color = DangerCoral, style = BadgeLabel)
        }
        OledPrimaryButton(
            "Save",
            onClick = {
                onSave(UpdateProfileRequest(
                    display_name = trimmedName.takeIf { it != profile.display_name },
                    handle = handle.takeIf { it != profile.handle },
                ))
            },
            modifier = Modifier.fillMaxWidth().padding(top = Lg),
            enabled = changed && nameValid && handleValid,
        )
    }
}

@Composable
private fun DiagnosticsCard(diagnostics: ConnectionDiagnostics) {
    val accent = when (diagnostics.state) {
        ConnectionState.LIVE -> ElectricCyan
        ConnectionState.CONNECTING -> MoltenAmber
        ConnectionState.OFFLINE -> DangerCoral
    }
    OledCard(Modifier.fillMaxWidth()) {
        Text("Connection diagnostics", style = ChannelHeader)
        FlowRow(
            Modifier.padding(vertical = Md),
            horizontalArrangement = Arrangement.spacedBy(Md),
            verticalArrangement = Arrangement.spacedBy(Sm),
        ) {
            Text(
                diagnostics.state.name, Modifier.background(accent.copy(alpha = .14f), PillShape).padding(Md, Xs),
                color = accent, style = BadgeLabel, maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
            val latency = diagnostics.roundTripMs?.takeIf { diagnostics.state == ConnectionState.LIVE }
            Text("RTT  " + (latency?.let { "$it ms" } ?: "—"), Modifier.padding(vertical = Xs), style = TimestampMono)
        }
        HorizontalDivider(color = HairlineBorder)
        Text("Sync · ${diagnostics.syncStatus}", Modifier.padding(top = Md), color = TextSecondary)
    }
}
