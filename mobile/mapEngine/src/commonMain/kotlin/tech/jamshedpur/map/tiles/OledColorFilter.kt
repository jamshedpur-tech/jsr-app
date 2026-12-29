package tech.jamshedpur.map.tiles

import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.ColorMatrix

/**
 * GPU color filters for third-party dev tiles. Production tiles are rendered with
 * `infra/tiles/style/steel-city-oled.json` and are already pure #000000, so they need none.
 *
 * Matrices use Compose's convention: 4x5 row-major, translation column in 0..255.
 */
object OledColorFilter {
    /**
     * Linear stretch that maps channel value [blackPoint] to 0 and keeps 255 at 255, so a
     * near-black dark basemap (for example #0E0E0E) becomes true OLED black.
     */
    fun crushBlacks(blackPoint: Int = 0x0E): ColorFilter {
        require(blackPoint in 0..254) { "blackPoint must be in 0..254" }
        val gain = 255f / (255f - blackPoint)
        val offset = -blackPoint * gain
        return ColorFilter.colorMatrix(
            ColorMatrix(
                floatArrayOf(
                    gain, 0f, 0f, 0f, offset,
                    0f, gain, 0f, 0f, offset,
                    0f, 0f, gain, 0f, offset,
                    0f, 0f, 0f, 1f, 0f,
                ),
            ),
        )
    }

    /**
     * Turns a light basemap into a dim, cool-tinted dark one: inverts luminance, desaturates and
     * scales the result down to [brightness] so roads read as Steel City slate lines on black.
     */
    fun invertToOled(brightness: Float = 0.55f): ColorFilter {
        require(brightness in 0f..1f) { "brightness must be in 0..1" }
        // Rec. 709 luma weights, inverted.
        val r = -0.2126f * brightness
        val g = -0.7152f * brightness
        val b = -0.0722f * brightness
        val base = 255f * brightness
        return ColorFilter.colorMatrix(
            ColorMatrix(
                floatArrayOf(
                    r * 0.80f, g * 0.80f, b * 0.80f, 0f, base * 0.80f,
                    r * 0.88f, g * 0.88f, b * 0.88f, 0f, base * 0.88f,
                    r, g, b, 0f, base,
                    0f, 0f, 0f, 1f, 0f,
                ),
            ),
        )
    }
}
