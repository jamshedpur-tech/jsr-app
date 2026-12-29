package tech.jamshedpur.app.ui.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withStyle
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
    onRadar: (() -> Unit)? = null,
) {
    Column(modifier.background(CanvasBlack).statusBarsPadding()) {
        Row(
            Modifier.fillMaxWidth().heightIn(min = 56.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            OledIconButton(JsrIcons.Menu, "Open channels", onMenu, tint = TextPrimary)
            Column(Modifier.weight(1f).padding(horizontal = Xs)) {
                Text(
                    buildAnnotatedString {
                        withStyle(SpanStyle(color = TextMuted)) { append("#") }
                        append(channelName)
                    },
                    color = TextPrimary, style = ChannelHeader,
                    maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
                if (!channelTopic.isNullOrBlank()) ChatLabel(channelTopic, style = SupportingText)
            }
            if (onRadar != null) OledIconButton(JsrIcons.Radar, "Jamshedpur Radar", onRadar, tint = TextSecondary)
            OledIconButton(JsrIcons.Users, "Show members", onMembers, tint = TextSecondary)
        }
        Spacer(Modifier.fillMaxWidth().height(1.dp).background(HairlineBorder))
    }
}
