package tech.jamshedpur.app.ui.chat

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import tech.jamshedpur.app.ui.theme.*

@Composable
fun ConnectionStatusBanner(message: String?, modifier: Modifier = Modifier) {
    AnimatedContent(
        targetState = message,
        modifier = modifier,
        transitionSpec = { fadeIn() togetherWith fadeOut() },
        label = "Connection status",
    ) { status ->
        if (status != null) {
            val accent = when {
                status.startsWith("Offline", ignoreCase = true) -> DangerCoral
                status.startsWith("Sync", ignoreCase = true) -> ElectricCyan
                else -> MoltenAmber
            }
            Row(
                Modifier.fillMaxWidth().background(SurfaceSlate).padding(horizontal = Lg, vertical = Sm),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Sm),
            ) {
                Spacer(Modifier.size(Sm).background(accent, PillShape))
                ChatLabel(status, color = TextPrimary)
            }
        } else {
            Spacer(Modifier.fillMaxWidth())
        }
    }
}
