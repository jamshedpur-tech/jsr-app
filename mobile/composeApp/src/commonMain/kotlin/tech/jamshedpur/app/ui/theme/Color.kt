package tech.jamshedpur.app.ui.theme

import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.compositeOver

val CanvasBlack = Color(0xFF000000)
val SurfaceObsidian = Color(0xFF0B0E14)
val SurfaceSlate = Color(0xFF121722)
val SurfaceHover = Color(0xFF1B2230)
val HairlineBorder = Color(0xFF242D3F)
val MoltenAmber = Color(0xFFFF8A2B)
val MoltenAmberGlow = Color(0x33FF8A2B)
val ElectricCyan = Color(0xFF22D3EE)
val ElectricCyanGlow = Color(0x2E22D3EE)
val TextPrimary = Color(0xFFF4F7FB)
val TextSecondary = Color(0xFF94A3B8)
val TextMuted = Color(0xFF64748B)
val DangerCoral = Color(0xFFF87171)
val SuccessEmerald = Color(0xFF34D399)
val WarningGold = Color(0xFFFBBF24)

/** Low-chroma dark avatar fills. Light initials stay readable on every tint. */
val AvatarTints: List<Color> = listOf(
    Color(0xFF262D3D), // slate
    Color(0xFF23332C), // muted sage
    Color(0xFF2A283E), // dusty indigo
    Color(0xFF332B24), // warm charcoal
    Color(0xFF243138), // steel teal
    Color(0xFF33262E), // muted plum
    Color(0xFF2B3026), // olive charcoal
    Color(0xFF292E38), // graphite
)

/** Stable on every platform because it does not rely on platform `hashCode` implementations. */
fun avatarTintFor(key: String): Color {
    var hash = 0
    for (char in key) hash = 31 * hash + char.code
    return AvatarTints[(hash and Int.MAX_VALUE) % AvatarTints.size]
}

/** Matches the `user_id % 8` rule for callers that hold a snowflake id. */
fun avatarTintFor(id: Long): Color = AvatarTints[id.mod(AvatarTints.size)]

/** App-specific roles that supplement MaterialTheme.colorScheme. */
@Immutable
data class JsrColors(
    val rail: Color = SurfaceObsidian,
    val card: Color = SurfaceSlate,
    val hover: Color = SurfaceHover,
    val hairline: Color = HairlineBorder,
    val muted: Color = TextMuted,
    val mention: Color = MoltenAmber,
    val mentionGlow: Color = MoltenAmberGlow,
    val online: Color = ElectricCyan,
    val onlineGlow: Color = ElectricCyanGlow,
    val success: Color = SuccessEmerald,
    val warning: Color = WarningGold,
    val danger: Color = DangerCoral,
)

internal val SteelCityColors = JsrColors()
val LocalJsrColors = staticCompositionLocalOf { SteelCityColors }

internal val SteelCityScheme = darkColorScheme(
    primary = MoltenAmber,
    onPrimary = CanvasBlack,
    primaryContainer = MoltenAmberGlow.compositeOver(SurfaceSlate),
    onPrimaryContainer = MoltenAmber,
    inversePrimary = Color(0xFF8A4000),
    secondary = ElectricCyan,
    onSecondary = CanvasBlack,
    secondaryContainer = ElectricCyanGlow.compositeOver(SurfaceSlate),
    onSecondaryContainer = ElectricCyan,
    tertiary = SuccessEmerald,
    onTertiary = CanvasBlack,
    tertiaryContainer = SuccessEmerald.copy(alpha = 0.18f).compositeOver(SurfaceSlate),
    onTertiaryContainer = SuccessEmerald,
    background = CanvasBlack,
    onBackground = TextPrimary,
    surface = CanvasBlack,
    onSurface = TextPrimary,
    surfaceVariant = SurfaceSlate,
    onSurfaceVariant = TextSecondary,
    surfaceTint = MoltenAmber,
    inverseSurface = TextPrimary,
    inverseOnSurface = SurfaceObsidian,
    error = DangerCoral,
    onError = CanvasBlack,
    errorContainer = DangerCoral.copy(alpha = 0.15f).compositeOver(SurfaceSlate),
    onErrorContainer = DangerCoral,
    outline = TextMuted,
    outlineVariant = HairlineBorder,
    scrim = CanvasBlack,
    surfaceBright = HairlineBorder,
    surfaceContainer = SurfaceSlate,
    surfaceContainerHigh = SurfaceHover,
    surfaceContainerHighest = HairlineBorder,
    surfaceContainerLow = SurfaceObsidian,
    surfaceContainerLowest = CanvasBlack,
    surfaceDim = CanvasBlack,
    primaryFixed = Color(0xFFFFDCC3),
    primaryFixedDim = MoltenAmber,
    onPrimaryFixed = CanvasBlack,
    onPrimaryFixedVariant = SurfaceHover,
    secondaryFixed = Color(0xFFB7F5FF),
    secondaryFixedDim = ElectricCyan,
    onSecondaryFixed = CanvasBlack,
    onSecondaryFixedVariant = SurfaceHover,
    tertiaryFixed = Color(0xFFAFF8D9),
    tertiaryFixedDim = SuccessEmerald,
    onTertiaryFixed = CanvasBlack,
    onTertiaryFixedVariant = SurfaceHover,
)
