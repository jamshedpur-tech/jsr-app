package tech.jamshedpur.app.ui.theme

import androidx.compose.material3.Typography
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp

// Line heights are stored as a ratio so they follow the resolved font size, including
// Android's nonlinear font scaling. At 1.0x they equal the listed sp values.
private fun style(size: Float, leading: Float, weight: FontWeight) = TextStyle(
    fontFamily = FontFamily.SansSerif,
    fontSize = size.sp,
    fontWeight = weight,
    lineHeight = (leading / size).em,
)

/** 22 / 28 SemiBold. */
val DisplayTitle = style(22f, 28f, FontWeight.SemiBold)

/** 22 / 28 SemiBold. Screen headers such as "Sign in to Jamshedpur". */
val ScreenTitle = style(22f, 28f, FontWeight.SemiBold)

/** 17 / 24 SemiBold. Channel and community titles. */
val ChannelHeader = style(17f, 24f, FontWeight.SemiBold)

/** 15 / 20 SemiBold. Author names and primary row labels. */
val MessageAuthor = style(15f, 20f, FontWeight.SemiBold)

/** 15 / 21 Regular. Message text and input values. */
val MessageBody = style(15f, 21f, FontWeight.Normal)

/** 14 / 20 Regular. Screen subtitles. */
val SubtitleText = style(14f, 20f, FontWeight.Normal)

/** 13 / 18 Regular. Field labels, helper copy and secondary metadata. */
val SupportingText = style(13f, 18f, FontWeight.Normal)

/** 12 / 16 Regular system sans with tabular figures, so times and counts do not jitter. */
val TimestampMono = style(12f, 16f, FontWeight.Normal).copy(fontFeatureSettings = "tnum")

/** 12 / 16 Medium. */
val BadgeLabel = style(12f, 16f, FontWeight.Medium)

/** 15 / 20 SemiBold. */
val ButtonLabel = style(15f, 20f, FontWeight.SemiBold)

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
    bodyMedium = SubtitleText,
    bodySmall = TimestampMono,
    labelLarge = ButtonLabel,
    labelMedium = BadgeLabel,
    labelSmall = BadgeLabel,
)
