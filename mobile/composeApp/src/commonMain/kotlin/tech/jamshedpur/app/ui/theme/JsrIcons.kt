package tech.jamshedpur.app.ui.theme

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.addPathNodes
import androidx.compose.ui.unit.dp

/** Single-tint glyphs. Parse each compact path only on first use. */
object JsrIcons {
    private val ink = SolidColor(Color.Black)

    private fun icon(
        name: String,
        path: String,
        filled: Boolean = false,
        mirror: Boolean = false,
    ) = lazy {
        ImageVector.Builder(
            name = name,
            defaultWidth = 24.dp,
            defaultHeight = 24.dp,
            viewportWidth = 24f,
            viewportHeight = 24f,
            autoMirror = mirror,
        ).addPath(
            pathData = addPathNodes(path),
            fill = if (filled) ink else null,
            stroke = if (filled) null else ink,
            strokeLineWidth = 1.85f,
            strokeLineCap = StrokeCap.Round,
            strokeLineJoin = StrokeJoin.Round,
        ).build()
    }

    val Hash by icon("Hash", "M10 3L6 21M18 3L14 21M4 8H21M3 16H20")

    val Megaphone by icon(
        "Megaphone",
        "M8 8L19 3V19L8 14H5A3 3 0 0 1 5 8ZM8 8V14M6 14L8 21H12L10 15M22 10V12",
    )

    val Send by icon("Send", "M3 3L22 12L3 21L6 12ZM6 12H14", mirror = true)

    val Attach by icon(
        "Attach",
        "M20.5 11L12 19.5A6 6 0 0 1 3.5 11L12 2.5A4 4 0 0 1 17.7 8.2" +
            "L9.2 16.7A2 2 0 0 1 6.4 13.9L14 6.3",
    )

    val Reply by icon(
        "Reply",
        "M10 4L2 11L10 18V14C16 14 19 16 22 20C21 12 17 8 10 8Z",
        mirror = true,
    )

    private const val DIAL = "M12 2.5A9.5 9.5 0 1 1 12 21.5A9.5 9.5 0 1 1 12 2.5Z"

    val SmileReaction by icon(
        "SmileReaction",
        DIAL + "M8.5 9V10M15.5 9V10M8 14C10 17.5 14 17.5 16 14",
    )

    val Compass by icon("Compass", DIAL + "M17 7L14 14L7 17L10 10ZM10 10L14 14")

    val Users by icon(
        "Users",
        "M9 4A3.5 3.5 0 1 1 9 11A3.5 3.5 0 1 1 9 4Z" +
            "M2 20V19C2 12.5 16 12.5 16 19V20M16 4.5C20 5 20 10.5 16 11" +
            "M18 14.5Q22 15.5 22 20",
    )

    val Settings by icon(
        "Settings",
        "M10 2H14L14.7 4.5L17 5.8L19.6 5.2L21.6 8.7L19.7 10.6V13.4L21.6 15.3" +
            "L19.6 18.8L17 18.2L14.7 19.5L14 22H10L9.3 19.5L7 18.2L4.4 18.8" +
            "L2.4 15.3L4.3 13.4V10.6L2.4 8.7L4.4 5.2L7 5.8L9.3 4.5Z" +
            "M12 8.7A3.3 3.3 0 1 1 12 15.3A3.3 3.3 0 1 1 12 8.7Z",
    )

    val ShieldFlag by icon(
        "ShieldFlag",
        "M12 2L20 5V11Q20 18 12 22Q4 18 4 11V5ZM10 16V7L15 9L10 11",
    )

    val Menu by icon("Menu", "M3 6H21M3 12H21M3 18H15", mirror = true)
    val Close by icon("Close", "M5 5L19 19M19 5L5 19")
    val Check by icon("Check", "M4 12L9.5 17.5L20 6.5")
    val DoubleCheck by icon("DoubleCheck", "M2 12L7 17L17 6.5M11 15.5L13 17.5L22 8")
    val ClockPending by icon("ClockPending", DIAL + "M12 6.5V12L16 14.5")
    val ErrorRetry by icon(
        "ErrorRetry",
        "M20 3V9H14M20 9A9 9 0 1 0 20.5 15M12 8V12.5M12 16V16.2",
    )
    val Plus by icon("Plus", "M12 4V20M4 12H20")
    val Minus by icon("Minus", "M4 12H20")

    /** Radar rings with a sweep line. */
    val Radar by icon(
        "Radar",
        DIAL + "M12 7A5 5 0 1 1 12 17A5 5 0 1 1 12 7ZM12 12L18.7 5.3M12 12H12.01",
    )

    /** Target ring with four ticks, for "My location". */
    val Locate by icon(
        "Locate",
        "M12 5A7 7 0 1 1 12 19A7 7 0 1 1 12 5ZM12 1.5V5M12 19V22.5M1.5 12H5M19 12H22.5" +
            "M12 10.5A1.5 1.5 0 1 1 12 13.5A1.5 1.5 0 1 1 12 10.5Z",
    )

    val MapPin by icon(
        "MapPin",
        "M12 22C12 22 4.5 14.5 4.5 9.5A7.5 7.5 0 0 1 19.5 9.5C19.5 14.5 12 22 12 22Z" +
            "M12 6.8A2.7 2.7 0 1 1 12 12.2A2.7 2.7 0 1 1 12 6.8Z",
    )

    /** Open crosshair for pin placement; the gap keeps the map point under it visible. */
    val Crosshair by icon(
        "Crosshair",
        "M12 2V9M12 15V22M2 12H9M15 12H22M12 11A1 1 0 1 1 12 13A1 1 0 1 1 12 11Z",
    )

    val ShareInvite by icon(
        "ShareInvite",
        "M6 9A3 3 0 1 1 6 15A3 3 0 1 1 6 9ZM18 2A3 3 0 1 1 18 8A3 3 0 1 1 18 2Z" +
            "M18 16A3 3 0 1 1 18 22A3 3 0 1 1 18 16ZM8.6 10.5L15.4 6.5M8.6 13.5L15.4 17.5",
    )

    val Search by icon("Search", "M10.5 3A7.5 7.5 0 1 1 10.5 18A7.5 7.5 0 1 1 10.5 3ZM16 16L21 21")
    val ChevronRight by icon("ChevronRight", "M9 5L16 12L9 19", mirror = true)
    val ArrowDown by icon("ArrowDown", "M12 3V21M5 14L12 21L19 14")
    val ArrowUp by icon("ArrowUp", "M12 21V3M5 10L12 3L19 10")
    val ArrowBack by icon("ArrowBack", "M20 12H4M11 5L4 12L11 19", mirror = true)
    val Clock by icon("Clock", DIAL + "M12 7V12L15 14")

    val SparkBolt by icon(
        "SparkBolt",
        "M11 2H18L12 10H20L6 23L10 14H3ZM5 2L5.8 4.2L8 5L5.8 5.8L5 8L4.2 5.8L2 5L4.2 4.2Z",
        filled = true,
    )

    val VerifiedBadge by icon(
        "VerifiedBadge",
        "M12 2L15 4L18.5 4.5L19.5 8L22 11L20.5 14.5L20 18L16.5 19L14 21.5" +
            "L12 21L10 21.5L7.5 19L4 18L3.5 14.5L2 11L4.5 8L5.5 4.5L9 4ZM8 12L11 15L16 9.5",
    )

    val Logout by icon(
        "Logout",
        "M11 3H5Q3 3 3 5V19Q3 21 5 21H11M9 12H22M17 7L22 12L17 17",
        mirror = true,
    )
}
