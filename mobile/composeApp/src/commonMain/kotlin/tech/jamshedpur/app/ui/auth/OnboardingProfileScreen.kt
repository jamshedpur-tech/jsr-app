package tech.jamshedpur.app.ui.auth

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import tech.jamshedpur.app.ui.theme.*

private val validHandle = Regex("[a-z0-9_]{3,24}")
private val words = Regex("\\s+")

@Composable
fun OnboardingProfileScreen(state: AuthUiState, onAction: (AuthAction) -> Unit) = AuthPage {
    val name = state.displayName.trim()
    val initials = name.split(words).take(2).joinToString("") {
        it.take(if (it.firstOrNull()?.isHighSurrogate() == true) 2 else 1)
    }.uppercase()
    OledAvatar(initials, size = 72.dp)
    Text("Create your profile", style = ScreenTitle, color = TextPrimary)
    OledCard(Modifier.fillMaxWidth()) {
        AuthField("Display Name", state.displayName, !state.busy) {
            if (it.length <= 40) onAction(AuthAction.NameChanged(it))
        }
        Text(
            "${state.displayName.length}/40", Modifier.align(Alignment.End).padding(top = Xs),
            style = TimestampMono, color = TextSecondary,
        )
        val handleValid = validHandle.matches(state.handle)
        val showError = state.handle.isNotEmpty() && !handleValid
        AuthField(
            "Handle", state.handle, !state.busy,
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Ascii),
            invalid = showError, prefix = { Text("@", color = MoltenAmber) },
        ) {
            onAction(AuthAction.HandleChanged(it.removePrefix("@").lowercase()))
        }
        Text(
            "Use 3–24 lowercase letters (a–z), digits or underscores.",
            Modifier.padding(top = Sm), color = if (showError) DangerCoral else TextSecondary,
            style = MaterialTheme.typography.bodyMedium,
        )
        Text("Locality & role · Optional", Modifier.padding(top = Xl), style = MessageAuthor)
        FlowRow(
            modifier = Modifier.padding(top = Sm),
            horizontalArrangement = Arrangement.spacedBy(Sm),
            verticalArrangement = Arrangement.spacedBy(Sm),
        ) {
            for (place in listOf("Bistupur", "Sakchi", "NIT JSR")) {
                val selected = state.locality == place
                FilterChip(
                    selected = selected, enabled = !state.busy,
                    onClick = { onAction(AuthAction.LocalityChanged(if (selected) null else place)) },
                    label = { Text(place) }, modifier = Modifier.sizeIn(minWidth = MinTouchTarget, minHeight = MinTouchTarget),
                )
            }
            FilterChip(
                selected = state.builder, enabled = !state.busy,
                onClick = { onAction(AuthAction.ToggleBuilder) },
                label = { Text("Builder") }, modifier = Modifier.sizeIn(minWidth = MinTouchTarget, minHeight = MinTouchTarget),
            )
        }
        AuthError(state.error)
        Spacer(Modifier.height(Lg))
        OledPrimaryButton(
            "Enter Steel City", { onAction(AuthAction.Enter) }, Modifier.fillMaxWidth(),
            enabled = !state.busy && name.isNotEmpty() && state.displayName.length <= 40 && handleValid,
        )
    }
}
