package tech.jamshedpur.map.tiles

import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.Shadow
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Fill
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.sp
import kotlin.math.pow
import tech.jamshedpur.map.camera.MapProjection
import tech.jamshedpur.map.geo.MercatorRect
import tech.jamshedpur.map.geo.WebMercator
import tech.jamshedpur.map.render.SteelCityMapColors
import tech.jamshedpur.map.tiles.JamshedpurSchematic.Kind

/**
 * True-black schematic of Jamshedpur drawn straight on the Canvas, under the raster tiles.
 *
 * It shows the Subarnarekha and Kharkai rivers, Jubilee (Jayanti Sarovar) and Dimna lakes, NH-18,
 * Marine Drive (NH-118), Tata-Kandra Road, the arterial and collector network, the main railway
 * line and locality labels. The geometry ships inside the app (~14 KB of encoded polylines), so
 * the map looks complete on the first frame, offline, and while tiles load. Tiles are opaque and
 * cover it once they arrive; [JamshedpurSchematic] is the same data the dev tiles are rendered from.
 *
 * Use one instance per map; it owns a reusable [Path] and must be drawn from the UI thread.
 */
class FallbackMapBackdrop(
    textMeasurer: TextMeasurer,
    labelStyle: TextStyle = DefaultLabelStyle,
) {
    private val path = Path()
    private val labels: List<PlaceLabel> = JamshedpurSchematic.places.map { place ->
        PlaceLabel(
            worldX = WebMercator.lngToX(place.lng),
            worldY = WebMercator.latToY(place.lat),
            layout = textMeasurer.measure(
                text = AnnotatedString(place.name),
                style = labelStyle,
                overflow = TextOverflow.Clip,
                softWrap = false,
                maxLines = 1,
            ),
        )
    }

    fun draw(scope: DrawScope, projection: MapProjection) {
        val density = projection.density
        val zoom = projection.zoom
        val strokeScale = widthScale(zoom) * density
        val marginWorld = 32.0 * density / projection.worldSizePx
        val v = projection.visibleWorldRect()
        val visible = MercatorRect(v.left - marginWorld, v.top - marginWorld, v.right + marginWorld, v.bottom + marginWorld)

        // Water.
        if (buildPath(Kind.LAKE, visible, projection, close = true)) {
            scope.drawPath(path, SteelCityMapColors.WaterFill, style = Fill)
            scope.drawPath(path, SteelCityMapColors.WaterEdge, style = Stroke(width = 1f * density))
        }
        if (buildPath(Kind.RIVER, visible, projection, close = false)) {
            val width = RIVER_DP * strokeScale
            scope.drawPath(path, SteelCityMapColors.WaterGlow, style = roundStroke(width * 3.2f))
            scope.drawPath(path, SteelCityMapColors.WaterLine, style = roundStroke(width))
        }

        // Roads and rail, back to front.
        val tertiaryAlpha = ramp(zoom, TERTIARY_FADE_START, TERTIARY_FADE_END)
        if (tertiaryAlpha > 0f && buildPath(Kind.TERTIARY, visible, projection, close = false)) {
            scope.drawPath(path, SteelCityMapColors.RoadTertiary, tertiaryAlpha, roundStroke(TERTIARY_DP * strokeScale))
        }
        val railAlpha = ramp(zoom, RAIL_FADE_START, RAIL_FADE_END)
        if (railAlpha > 0f && buildPath(Kind.RAIL, visible, projection, close = false)) {
            val dash = PathEffect.dashPathEffect(floatArrayOf(6f * density, 4f * density))
            scope.drawPath(
                path,
                SteelCityMapColors.Rail,
                railAlpha,
                Stroke(width = RAIL_DP * strokeScale, cap = StrokeCap.Butt, pathEffect = dash),
            )
        }
        stroke(scope, Kind.SECONDARY, SteelCityMapColors.RoadSecondary, SECONDARY_DP * strokeScale, visible, projection)
        stroke(scope, Kind.PRIMARY, SteelCityMapColors.RoadPrimary, PRIMARY_DP * strokeScale, visible, projection)
        stroke(scope, Kind.TRUNK, SteelCityMapColors.RoadTrunk, TRUNK_DP * strokeScale, visible, projection)

        // Locality labels.
        val labelAlpha = ramp(zoom, LABEL_FADE_START, LABEL_FADE_END)
        if (labelAlpha > 0f) drawLabels(scope, projection, labelAlpha)
    }

    private fun stroke(
        scope: DrawScope,
        kind: Kind,
        color: Color,
        width: Float,
        visible: MercatorRect,
        projection: MapProjection,
    ) {
        if (buildPath(kind, visible, projection, close = false)) {
            scope.drawPath(path, color, style = roundStroke(width))
        }
    }

    private fun drawLabels(scope: DrawScope, projection: MapProjection, alpha: Float) {
        val density = projection.density
        val gap = 3f * density
        val width = scope.size.width
        val height = scope.size.height
        for (label in labels) {
            val x = projection.worldToScreenX(label.worldX)
            val y = projection.worldToScreenY(label.worldY)
            val w = label.layout.size.width
            val h = label.layout.size.height
            if (x + w < 0f || x - w > width || y + h + gap < 0f || y - gap > height) continue
            scope.drawCircle(
                color = SteelCityMapColors.TextSecondary,
                radius = 1.8f * density,
                center = Offset(x, y),
                alpha = 0.6f * alpha,
            )
            scope.drawText(
                textLayoutResult = label.layout,
                color = SteelCityMapColors.TextSecondary,
                topLeft = Offset(x - w / 2f, y + gap),
                alpha = alpha,
                shadow = LabelHalo,
            )
        }
    }

    /** Rebuilds [path] with every [kind] polyline that overlaps [visible]. False when empty. */
    private fun buildPath(kind: Kind, visible: MercatorRect, projection: MapProjection, close: Boolean): Boolean {
        path.rewind()
        var any = false
        for (feature in SchematicGeometry.byKind[kind].orEmpty()) {
            val box = feature.bounds
            if (box.right < visible.left || box.left > visible.right ||
                box.bottom < visible.top || box.top > visible.bottom
            ) {
                continue
            }
            val c = feature.coords
            path.moveTo(projection.worldToScreenX(c[0]), projection.worldToScreenY(c[1]))
            var i = 2
            while (i < c.size) {
                path.lineTo(projection.worldToScreenX(c[i]), projection.worldToScreenY(c[i + 1]))
                i += 2
            }
            if (close) path.close()
            any = true
        }
        return any
    }

    private class PlaceLabel(val worldX: Double, val worldY: Double, val layout: TextLayoutResult)

    companion object {
        val DefaultLabelStyle: TextStyle = TextStyle(
            fontSize = 11.sp,
            fontWeight = FontWeight.Medium,
            letterSpacing = 0.3.sp,
        )

        private val LabelHalo = Shadow(color = Color.Black, offset = Offset.Zero, blurRadius = 6f)

        private const val RIVER_DP = 2.6f
        private const val TRUNK_DP = 2.2f
        private const val PRIMARY_DP = 1.7f
        private const val SECONDARY_DP = 1.2f
        private const val TERTIARY_DP = 0.8f
        private const val RAIL_DP = 1.0f

        private const val TERTIARY_FADE_START = 12.5f
        private const val TERTIARY_FADE_END = 13.2f
        private const val RAIL_FADE_START = 11.2f
        private const val RAIL_FADE_END = 11.8f
        private const val LABEL_FADE_START = 11.6f
        private const val LABEL_FADE_END = 12.2f

        /** Line widths grow gently with zoom: 2^((z - 13) * 0.55), clamped to 0.55..2.6. */
        internal fun widthScale(zoom: Float): Float =
            2.0.pow((zoom - 13.0) * 0.55).toFloat().coerceIn(0.55f, 2.6f)

        private fun ramp(zoom: Float, start: Float, end: Float): Float =
            ((zoom - start) / (end - start)).coerceIn(0f, 1f)

        private fun roundStroke(width: Float) =
            Stroke(width = width, cap = StrokeCap.Round, join = StrokeJoin.Round)
    }
}

/** Remembers a [FallbackMapBackdrop] for the current density and font scale. */
@Composable
fun rememberFallbackMapBackdrop(
    labelStyle: TextStyle = FallbackMapBackdrop.DefaultLabelStyle,
): FallbackMapBackdrop {
    val textMeasurer = rememberTextMeasurer()
    return remember(textMeasurer, labelStyle) { FallbackMapBackdrop(textMeasurer, labelStyle) }
}

/** [JamshedpurSchematic] decoded once per process into Mercator coordinates. */
internal object SchematicGeometry {
    class Feature(
        val kind: Kind,
        /** Interleaved Mercator x, y. */
        val coords: DoubleArray,
        val bounds: MercatorRect,
    )

    val byKind: Map<Kind, List<Feature>> by lazy {
        JamshedpurSchematic.layers
            .flatMap { layer -> layer.polylines.map { toFeature(layer.kind, decodePolyline(it)) } }
            .filter { it.coords.size >= 4 }
            .groupBy { it.kind }
    }

    private fun toFeature(kind: Kind, latLng: DoubleArray): Feature {
        val coords = DoubleArray(latLng.size)
        var left = Double.POSITIVE_INFINITY
        var top = Double.POSITIVE_INFINITY
        var right = Double.NEGATIVE_INFINITY
        var bottom = Double.NEGATIVE_INFINITY
        var i = 0
        while (i < latLng.size) {
            val x = WebMercator.lngToX(latLng[i + 1])
            val y = WebMercator.latToY(latLng[i])
            coords[i] = x
            coords[i + 1] = y
            if (x < left) left = x
            if (x > right) right = x
            if (y < top) top = y
            if (y > bottom) bottom = y
            i += 2
        }
        return Feature(kind, coords, MercatorRect(left, top, right, bottom))
    }
}

/** Decodes a Google encoded polyline (precision 1e5) into interleaved lat, lng degrees. */
internal fun decodePolyline(encoded: String): DoubleArray {
    val out = ArrayList<Double>(encoded.length / 2)
    var index = 0
    var lat = 0
    var lng = 0
    while (index < encoded.length) {
        var result = 0
        var shift = 0
        var b: Int
        do {
            b = encoded[index++].code - 63
            result = result or ((b and 0x1F) shl shift)
            shift += 5
        } while (b >= 0x20 && index < encoded.length)
        lat += if ((result and 1) != 0) (result shr 1).inv() else (result shr 1)

        if (index >= encoded.length) break
        result = 0
        shift = 0
        do {
            b = encoded[index++].code - 63
            result = result or ((b and 0x1F) shl shift)
            shift += 5
        } while (b >= 0x20 && index < encoded.length)
        lng += if ((result and 1) != 0) (result shr 1).inv() else (result shr 1)

        out.add(lat / 1e5)
        out.add(lng / 1e5)
    }
    return out.toDoubleArray()
}
