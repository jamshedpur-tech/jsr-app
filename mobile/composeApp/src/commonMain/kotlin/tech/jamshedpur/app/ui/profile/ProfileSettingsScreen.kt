package tech.jamshedpur.app.ui.profile

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.wrapContentHeight
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import jsr.v1.UpdateProfileRequest
import jsr.v1.UserProfile
import tech.jamshedpur.app.ui.members.publicHandle
import tech.jamshedpur.app.ui.members.verifiedSummary
import tech.jamshedpur.app.ui.shell.initialsOf
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.ChannelHeader
import tech.jamshedpur.app.ui.theme.DangerCoral
import tech.jamshedpur.app.ui.theme.ElectricCyan
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.JsrTextField
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageBody
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledAvatar
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.OledSecondaryButton
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SupportingText
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextMuted
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.TimestampMono
import tech.jamshedpur.app.ui.theme.Xl
import tech.jamshedpur.app.ui.theme.Xs

enum class ConnectionState { LIVE, CONNECTING, OFFLINE }

data class ConnectionDiagnostics(
    val state: ConnectionState,
    val roundTripMs: Long?,
    val syncStatus: String,
)

private val validHandle = Regex("[a-z0-9_]{3,24}")
private const val NameLimit = 40
private val RowHeight = 52.dp

/** 11 / 16 Medium, +0.06em, uppercase. */
private val SectionLabel = SupportingText.copy(
    fontSize = 11.sp,
    lineHeight = (16f / 11f).em,
    fontWeight = FontWeight.Medium,
    letterSpacing = 0.06.em,
)

/**
 * Native grouped settings list: identity header, then PROFILE, PREFERENCES, CONNECTION and
 * ACCOUNT sections of 52dp rows separated by hairlines. The name and handle editor expands
 * inline under its row so saving works without a sheet.
 */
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
    var editing by rememberSaveable(profile.id) { mutableStateOf(false) }
    var showDiagnostics by rememberSaveable { mutableStateOf(false) }
    Column(
        modifier.fillMaxSize().background(CanvasBlack).imePadding().verticalScroll(rememberScrollState()),
    ) {
        // End padding keeps the title clear of a host-provided close button on the same line.
        Text(
            "Settings",
            Modifier.fillMaxWidth().heightIn(min = MinTouchTarget)
                .padding(start = Lg, end = MinTouchTarget + Sm)
                .wrapContentHeight(Alignment.CenterVertically)
                .semantics { heading() },
            style = ScreenTitle, color = TextPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
        IdentityHeader(profile)
        SectionDivider()

        SectionHeader("PROFILE")
        SettingsRow(
            "Edit name & handle",
            Modifier.semantics { stateDescription = if (editing) "Expanded" else "Collapsed" }
                .clickable(role = Role.Button) { editing = !editing },
        ) { Chevron(expanded = editing) }
        if (editing) {
            ProfileEditor(
                profile,
                onSave = {
                    onSave(it)
                    editing = false
                },
                onCancel = { editing = false },
            )
        }
        SectionDivider()

        SectionHeader("PREFERENCES")
        SettingsRow(
            "Mute notifications",
            Modifier.toggleable(notificationsMuted, role = Role.Switch, onValueChange = onMuteChange),
        ) {
            Switch(
                checked = notificationsMuted,
                onCheckedChange = null,
                colors = SwitchDefaults.colors(
                    checkedThumbColor = CanvasBlack,
                    checkedTrackColor = TextPrimary,
                    checkedBorderColor = TextPrimary,
                    uncheckedThumbColor = TextSecondary,
                    uncheckedTrackColor = SurfaceSlate,
                    uncheckedBorderColor = HairlineBorder,
                ),
            )
        }
        SectionDivider()

        SectionHeader("CONNECTION")
        RealtimeStatusRow(diagnostics, showDiagnostics) { showDiagnostics = !showDiagnostics }
        if (showDiagnostics) DiagnosticsDetails(diagnostics)
        SectionDivider()

        SectionHeader("ACCOUNT")
        SettingsRow(
            "Sign out",
            Modifier.clickable(role = Role.Button, onClick = onSignOut),
            labelColor = DangerCoral,
            labelWeight = FontWeight.Medium,
        )
    }
}

@Composable
private fun IdentityHeader(profile: UserProfile) {
    Row(
        Modifier.fillMaxWidth().padding(horizontal = Lg, vertical = Xl),
        horizontalArrangement = Arrangement.spacedBy(Lg),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        OledAvatar(initialsOf(profile.display_name), size = 56.dp, seedKey = profile.id.toString())
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                profile.display_name, style = ChannelHeader, color = TextPrimary,
                maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
            // Server-assigned `u_<digits>` handles are hidden; the email identifies the account instead.
            val subtitle = listOfNotNull(publicHandle(profile.handle), profile.email.takeIf { it.isNotBlank() })
                .joinToString(" · ")
            if (subtitle.isNotEmpty()) {
                Text(subtitle, style = SupportingText, color = TextSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            verifiedSummary(profile.verified_badge)?.let { badges ->
                Row(horizontalArrangement = Arrangement.spacedBy(Xs), verticalAlignment = Alignment.CenterVertically) {
                    Icon(JsrIcons.VerifiedBadge, null, Modifier.size(14.dp), tint = TextMuted)
                    Text(badges, style = TimestampMono, color = TextMuted, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
        }
    }
}

@Composable
private fun SectionHeader(label: String) {
    Text(
        label,
        Modifier.fillMaxWidth().padding(start = Lg, end = Lg, top = Lg, bottom = Xs).semantics { heading() },
        style = SectionLabel, color = TextMuted, maxLines = 1, overflow = TextOverflow.Ellipsis,
    )
}

@Composable
private fun SectionDivider() {
    HorizontalDivider(Modifier.padding(top = Sm), thickness = 1.dp, color = HairlineBorder)
}

/** Pass the click or toggle behaviour in [modifier] so the ripple and target cover the full row. */
@Composable
private fun SettingsRow(
    label: String,
    modifier: Modifier = Modifier,
    labelColor: Color = TextPrimary,
    labelWeight: FontWeight = FontWeight.Normal,
    trailing: @Composable RowScope.() -> Unit = {},
) {
    Row(
        modifier.fillMaxWidth().heightIn(min = RowHeight).padding(horizontal = Lg, vertical = Xs),
        horizontalArrangement = Arrangement.spacedBy(Md),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            label, Modifier.weight(1f),
            style = MessageBody.copy(fontWeight = labelWeight), color = labelColor,
            maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
        trailing()
    }
}

@Composable
private fun Chevron(expanded: Boolean) {
    Icon(
        JsrIcons.ChevronRight, null,
        Modifier.size(20.dp).rotate(if (expanded) 90f else 0f),
        tint = TextMuted,
    )
}

@Composable
private fun ProfileEditor(
    profile: UserProfile,
    onSave: (UpdateProfileRequest) -> Unit,
    onCancel: () -> Unit,
) {
    var name by rememberSaveable(profile.id, profile.display_name) { mutableStateOf(profile.display_name) }
    var handle by rememberSaveable(profile.id, profile.handle) { mutableStateOf(profile.handle) }
    val trimmedName = name.trim()
    val nameValid = trimmedName.length in 1..NameLimit
    val handleValid = validHandle.matches(handle)
    val changed = trimmedName != profile.display_name || handle != profile.handle

    Column(
        Modifier.fillMaxWidth().padding(start = Lg, end = Lg, top = Xs, bottom = Lg),
        verticalArrangement = Arrangement.spacedBy(Lg),
    ) {
        JsrTextField(
            value = name,
            onValueChange = { name = it },
            label = "Display name",
            isError = !nameValid,
            supportingText = if (nameValid) null else "Use 1–40 characters.",
            keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Words, imeAction = ImeAction.Next),
        )
        JsrTextField(
            value = handle,
            onValueChange = { handle = it.removePrefix("@").lowercase() },
            label = "Handle",
            prefix = "@",
            isError = !handleValid,
            supportingText = "Letters, numbers, underscores · 3–24 chars",
            keyboardOptions = KeyboardOptions(
                keyboardType = KeyboardType.Ascii, imeAction = ImeAction.Done, autoCorrectEnabled = false,
            ),
        )
        Row(horizontalArrangement = Arrangement.spacedBy(Md)) {
            OledSecondaryButton("Cancel", onCancel, Modifier.weight(1f))
            OledPrimaryButton(
                "Save",
                onClick = {
                    onSave(UpdateProfileRequest(
                        display_name = trimmedName.takeIf { it != profile.display_name },
                        handle = handle.takeIf { it != profile.handle },
                    ))
                },
                modifier = Modifier.weight(1f),
                enabled = changed && nameValid && handleValid,
            )
        }
    }
}

@Composable
private fun RealtimeStatusRow(diagnostics: ConnectionDiagnostics, expanded: Boolean, onToggle: () -> Unit) {
    val (dot, status) = statusOf(diagnostics)
    SettingsRow(
        "Realtime status",
        Modifier.semantics { stateDescription = if (expanded) "Expanded" else "Collapsed" }
            .clickable(role = Role.Button, onClickLabel = "Show connection details", onClick = onToggle),
    ) {
        Box(Modifier.size(8.dp).background(dot, CircleShape))
        Text(status, style = TimestampMono, color = TextSecondary, maxLines = 1)
        Chevron(expanded)
    }
}

@Composable
private fun DiagnosticsDetails(diagnostics: ConnectionDiagnostics) {
    val latency = diagnostics.roundTripMs?.takeIf { diagnostics.state == ConnectionState.LIVE }
    Column(
        Modifier.fillMaxWidth().padding(start = Lg, end = Lg, bottom = Sm),
        verticalArrangement = Arrangement.spacedBy(Xs),
    ) {
        DiagnosticLine("State", statusOf(diagnostics).second.substringBefore(" ·"))
        DiagnosticLine("Round trip", latency?.let { "$it ms" } ?: "—")
        DiagnosticLine("Sync", diagnostics.syncStatus.ifBlank { "—" })
    }
}

@Composable
private fun DiagnosticLine(label: String, value: String) {
    Text(
        "$label · $value", style = TimestampMono, color = TextMuted,
        maxLines = 2, overflow = TextOverflow.Ellipsis,
    )
}

private fun statusOf(diagnostics: ConnectionDiagnostics): Pair<Color, String> = when (diagnostics.state) {
    ConnectionState.LIVE -> ElectricCyan to (diagnostics.roundTripMs?.let { "Live · $it ms" } ?: "Live")
    ConnectionState.CONNECTING -> MoltenAmber to "Connecting"
    ConnectionState.OFFLINE -> DangerCoral to "Offline"
}
