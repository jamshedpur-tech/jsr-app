package tech.jamshedpur.app.ui.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import tech.jamshedpur.app.ui.theme.*

@Composable
internal fun ChatLabel(
    text: String,
    modifier: Modifier = Modifier,
    color: Color = TextSecondary,
    style: TextStyle = BadgeLabel,
) {
    Text(text, modifier, color = color, style = style, maxLines = 1, overflow = TextOverflow.Ellipsis)
}

@Composable
fun ChatTopBar(
    channelName: String,
    channelTopic: String?,
    onMenu: () -> Unit,
    onMembers: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Column(modifier.background(CanvasBlack).statusBarsPadding()) {
        Row(
            Modifier.fillMaxWidth().padding(vertical = Xs),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            OledIconButton(JsrIcons.Menu, "Open channels", onMenu)
            Column(Modifier.weight(1f).padding(horizontal = Xs)) {
                ChatLabel("#$channelName", color = TextPrimary, style = ChannelHeader)
                if (!channelTopic.isNullOrBlank()) ChatLabel(channelTopic)
            }
            Box {
                OledIconButton(JsrIcons.Users, "Show members", onMembers)
                Spacer(
                    Modifier.align(Alignment.TopEnd).padding(10.dp)
                        .size(Sm).background(ElectricCyan, PillShape),
                )
            }
        }
        Spacer(Modifier.fillMaxWidth().height(1.dp).background(HairlineBorder))
    }
}
