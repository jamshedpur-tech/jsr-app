package tech.jamshedpur.app.ui.auth

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.wrapContentHeight
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.FilterChip
import androidx.compose.material3.FilterChipDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import tech.jamshedpur.app.ui.theme.BadgeLabel
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrTextField
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SubtitleText
import tech.jamshedpur.app.ui.theme.SurfaceHover
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.Xl

private val validHandle = Regex("[a-z0-9_]{3,24}")
private const val NameLimit = 40
private const val CounterThreshold = 30
private val Localities = listOf("Bistupur", "Sakchi", "NIT JSR")

@Composable
fun OnboardingProfileScreen(state: AuthUiState, onAction: (AuthAction) -> Unit) {
    val name = state.displayName.trim()
    val handleValid = validHandle.matches(state.handle)
    val canEnter = !state.busy && name.isNotEmpty() && state.displayName.length <= NameLimit && handleValid
    val enter = { if (canEnter) onAction(AuthAction.Enter) }
    AuthScaffold(
        bottomBar = {
            AuthBottomBar {
                OledPrimaryButton("Continue", enter, Modifier.fillMaxWidth(), enabled = canEnter)
            }
        },
    ) {
        AuthHeading("Create your profile", "Choose how people see you in channels.")
        Spacer(Modifier.height(28.dp))
        JsrTextField(
            value = state.displayName,
            onValueChange = { if (it.length <= NameLimit) onAction(AuthAction.NameChanged(it)) },
            label = "Display name",
            enabled = !state.busy,
            counterText = state.displayName.length.takeIf { it > CounterThreshold }?.let { "$it/$NameLimit" },
            keyboardOptions = KeyboardOptions(
                capitalization = KeyboardCapitalization.Words, imeAction = ImeAction.Next,
            ),
        )
        Spacer(Modifier.height(20.dp))
        val showError = state.handle.isNotEmpty() && !handleValid
        JsrTextField(
            value = state.handle,
            onValueChange = { onAction(AuthAction.HandleChanged(it.removePrefix("@").lowercase())) },
            label = "Handle",
            prefix = "@",
            enabled = !state.busy,
            isError = showError,
            supportingText = "Letters, numbers, underscores · 3–24 chars",
            keyboardOptions = KeyboardOptions(
                keyboardType = KeyboardType.Ascii, imeAction = ImeAction.Done, autoCorrectEnabled = false,
            ),
            keyboardActions = KeyboardActions(onDone = {
                if (canEnter) enter() else defaultKeyboardAction(ImeAction.Done)
            }),
        )
        AuthError(state.error)
        Spacer(Modifier.height(Lg))
        OptionalDetails(state, onAction)
    }
}

// Collapsed by default so the form stays two fields tall above the keyboard.
@Composable
private fun OptionalDetails(state: AuthUiState, onAction: (AuthAction) -> Unit) {
    var expanded by rememberSaveable { mutableStateOf(state.locality != null || state.builder) }
    Text(
        if (expanded) "− Hide locality and role" else "+ Add locality or role (optional)",
        Modifier.fillMaxWidth().heightIn(min = MinTouchTarget)
            .clickable(role = Role.Button) { expanded = !expanded }
            .wrapContentHeight(Alignment.CenterVertically),
        style = SubtitleText, color = TextSecondary, maxLines = 2, overflow = TextOverflow.Ellipsis,
    )
    AnimatedVisibility(expanded) {
        FlowRow(
            Modifier.fillMaxWidth().padding(top = Sm, bottom = Xl),
            horizontalArrangement = Arrangement.spacedBy(Sm),
        ) {
            for (place in Localities) {
                val selected = state.locality == place
                CompactChip(place, selected, !state.busy) {
                    onAction(AuthAction.LocalityChanged(if (selected) null else place))
                }
            }
            CompactChip("Builder", state.builder, !state.busy) { onAction(AuthAction.ToggleBuilder) }
        }
    }
}

@Composable
private fun CompactChip(label: String, selected: Boolean, enabled: Boolean, onClick: () -> Unit) {
    // FilterChip keeps a 48dp touch target around its 32dp visual height.
    FilterChip(
        selected = selected,
        onClick = onClick,
        label = { Text(label, style = BadgeLabel, maxLines = 1, overflow = TextOverflow.Ellipsis) },
        enabled = enabled,
        colors = FilterChipDefaults.filterChipColors(
            labelColor = TextSecondary,
            selectedContainerColor = SurfaceHover,
            selectedLabelColor = TextPrimary,
        ),
        border = FilterChipDefaults.filterChipBorder(
            enabled = enabled,
            selected = selected,
            borderColor = HairlineBorder,
            selectedBorderColor = HairlineBorder,
        ),
    )
}
