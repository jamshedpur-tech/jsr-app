package tech.jamshedpur.app.ui.theme

import androidx.compose.material3.Typography
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp

// Relative line heights follow the resolved font size, including nonlinear font scaling.
private fun style(size: Int, weight: FontWeight, leading: Float = 1.4f) = TextStyle(
    fontFamily = FontFamily.SansSerif,
    fontSize = size.sp,
    fontWeight = weight,
    lineHeight = leading.em,
)

val DisplayTitle = style(34, FontWeight.Bold, 1.3f)
val ScreenTitle = style(24, FontWeight.Bold, 1.35f)
val ChannelHeader = style(18, FontWeight.SemiBold)
val MessageAuthor = style(15, FontWeight.SemiBold)
val MessageBody = style(16, FontWeight.Normal, 1.5f)
val TimestampMono = style(12, FontWeight.Normal).copy(fontFamily = FontFamily.Monospace)
val BadgeLabel = style(12, FontWeight.SemiBold)
val ButtonLabel = style(16, FontWeight.Bold)

internal val SteelCityTypography = Typography(
    displayLarge = DisplayTitle,
    displayMedium = DisplayTitle,
    displaySmall = DisplayTitle,
    headlineLarge = DisplayTitle,
    headlineMedium = ScreenTitle,
    headlineSmall = ScreenTitle,
    titleLarge = ScreenTitle,
    titleMedium = ChannelHeader,
    titleSmall = MessageAuthor,
    bodyLarge = MessageBody,
    bodyMedium = MessageBody.copy(fontSize = 14.sp),
    bodySmall = TimestampMono,
    labelLarge = ButtonLabel,
    labelMedium = BadgeLabel,
    labelSmall = BadgeLabel,
)
