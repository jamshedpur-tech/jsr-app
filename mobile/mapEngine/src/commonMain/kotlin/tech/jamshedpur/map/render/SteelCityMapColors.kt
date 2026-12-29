package tech.jamshedpur.map.render

import androidx.compose.ui.graphics.Color

/**
 * "Steel City OLED" tokens (AGENTS.md §4) plus the map-only shades derived from them.
 * Map shades are pre-composited over #000000 so the Compose backdrop, the dev tiles
 * (infra/tiles/generate_dev_tiles.py) and the production style (steel-city-oled.json) match.
 */
object SteelCityMapColors {
    val CanvasBlack = Color(0xFF000000)
    val SurfaceObsidian = Color(0xFF0B0E14)
    val SurfaceSlate = Color(0xFF121722)
    val SurfaceHover = Color(0xFF1B2230)
    val HairlineBorder = Color(0xFF242D3F)
    val MoltenAmber = Color(0xFFFF8A2B)
    val ElectricCyan = Color(0xFF22D3EE)
    val TextPrimary = Color(0xFFF4F7FB)
    val TextSecondary = Color(0xFF94A3B8)
    val DangerCoral = Color(0xFFF87171)
    val SuccessEmerald = Color(0xFF34D399)

    val WaterFill = Color(0xFF0A2A33)
    val WaterLine = Color(0xFF0E3B46)
    val WaterEdge = Color(0xFF145566)
    val WaterGlow = Color(0x1422D3EE)

    /** MoltenAmber at 55 % over black. */
    val RoadTrunk = Color(0xFF8C4C18)
    val RoadPrimary = Color(0xFF2A3448)
    val RoadSecondary = HairlineBorder
    val RoadTertiary = SurfaceHover
    val Rail = Color(0xFF343B4A)
}
