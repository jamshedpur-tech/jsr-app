package tech.jamshedpur.app.ui.chat

import androidx.compose.animation.core.*
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.unit.dp
import kotlin.math.PI
import kotlin.math.sin
import tech.jamshedpur.app.ui.theme.*

@Composable
fun TypingIndicator(users: List<String>, modifier: Modifier = Modifier) {
    if (users.isEmpty()) return
    val phase by rememberInfiniteTransition(label = "Typing").animateFloat(
        0f, 2f * PI.toFloat(), infiniteRepeatable(tween(1000, easing = LinearEasing)),
        label = "Dot wave",
    )
    Row(
        modifier.fillMaxWidth().padding(horizontal = Lg, vertical = Xs),
        horizontalArrangement = Arrangement.spacedBy(Xs),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        repeat(3) { index ->
            Spacer(
                Modifier.size(5.dp).graphicsLayer {
                    translationY = -3.dp.toPx() * sin(phase - index * 0.9f)
                }.background(ElectricCyan, PillShape),
            )
        }
        val names = users.take(2).joinToString() + if (users.size > 2) " +${users.size - 2}" else ""
        ChatLabel(names, Modifier.weight(1f, fill = false), color = TextPrimary)
        ChatLabel(if (users.size == 1) "is typing..." else "are typing...")
    }
}
