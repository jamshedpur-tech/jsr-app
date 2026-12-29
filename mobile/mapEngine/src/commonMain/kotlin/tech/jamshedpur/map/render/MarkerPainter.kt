package tech.jamshedpur.map.render

import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.sp
import tech.jamshedpur.map.camera.MapProjection
import tech.jamshedpur.map.cluster.ClusterItem
import tech.jamshedpur.map.cluster.MapMarker
import tech.jamshedpur.map.cluster.MarkerMetrics
import tech.jamshedpur.map.cluster.MarkerShape
import tech.jamshedpur.map.geo.UserLocation

/**
 * Draws pins, clusters and the user location. Count and label layouts are cached, so a frame
 * with 500 pins does no text measuring. One instance per map, UI thread only.
 */
internal class MarkerPainter(
    private val textMeasurer: TextMeasurer,
    private val countStyle: TextStyle = DefaultCountStyle,
    private val labelStyle: TextStyle = DefaultLabelStyle,
) {
    private val path = Path()
    private val countLayouts = HashMap<String, TextLayoutResult>()
    private val labelLayouts = HashMap<String, TextLayoutResult>()

    fun drawItems(scope: DrawScope, items: List<ClusterItem>, projection: MapProjection) {
        val density = projection.density
        val cull = (MarkerMetrics.CLUSTER_MAX_RADIUS_DP * 2f) * density
        val width = scope.size.width
        val height = scope.size.height
        var hasSelected = false
        for (item in items) {
            val x = projection.worldToScreenX(item.worldX)
            val y = projection.worldToScreenY(item.worldY)
            if (x < -cull || x > width + cull || y < -cull || y > height + cull) continue
            when (item) {
                is ClusterItem.Single -> {
                    if (item.marker.isSelected) {
                        hasSelected = true
                    } else {
                        drawPin(scope, item.marker, x, y, density)
                    }
                }
                is ClusterItem.Cluster -> drawCluster(scope, item, x, y, density)
            }
        }
        if (!hasSelected) return
        // Selected pins go on top of everything else.
        for (item in items) {
            if (item !is ClusterItem.Single || !item.marker.isSelected) continue
            val x = projection.worldToScreenX(item.worldX)
            val y = projection.worldToScreenY(item.worldY)
            if (x < -cull || x > width + cull || y < -cull || y > height + cull) continue
            drawPin(scope, item.marker, x, y, density)
            item.marker.label?.takeIf { it.isNotBlank() }?.let { drawLabel(scope, it, x, y, density) }
        }
    }

    fun drawUserLocation(scope: DrawScope, location: UserLocation, projection: MapProjection) {
        val density = projection.density
        val center = projection.latLngToScreen(location.latLng)
        val accuracy = location.accuracyM
        if (accuracy != null && accuracy > 0f) {
            val radius = projection.metersToPx(accuracy.toDouble(), location.latLng.lat)
            if (radius > 8f * density) {
                scope.drawCircle(SteelCityMapColors.ElectricCyan, radius, center, alpha = 0.12f)
                scope.drawCircle(
                    SteelCityMapColors.ElectricCyan,
                    radius,
                    center,
                    alpha = 0.35f,
                    style = Stroke(width = 1f * density),
                )
            }
        }
        scope.drawCircle(SteelCityMapColors.ElectricCyan, 11f * density, center, alpha = 0.22f)
        scope.drawCircle(SteelCityMapColors.CanvasBlack, 7.5f * density, center)
        scope.drawCircle(SteelCityMapColors.ElectricCyan, 5.5f * density, center)
    }

    /** Drops cached text layouts, for example after the marker list changed completely. */
    fun trimCaches() {
        if (countLayouts.size > MAX_CACHED_LAYOUTS) countLayouts.clear()
        if (labelLayouts.size > MAX_CACHED_LAYOUTS) labelLayouts.clear()
    }

    private fun drawPin(scope: DrawScope, marker: MapMarker, x: Float, y: Float, density: Float) {
        val accent = Color(marker.accentArgb)
        val fill = Color(marker.fillArgb)
        val r = (if (marker.isSelected) MarkerMetrics.SELECTED_RADIUS_DP else MarkerMetrics.SINGLE_RADIUS_DP) * density
        val center = Offset(x, y)
        if (marker.isSelected) {
            scope.drawCircle(accent, r * 2.1f, center, alpha = 0.18f)
            scope.drawCircle(accent, r * 1.55f, center, alpha = 0.30f, style = Stroke(width = 1.5f * density))
        }
        val outline = Stroke(width = 2f * density)
        val halo = Stroke(width = 4.5f * density)
        when (marker.shape) {
            MarkerShape.CIRCLE -> {
                scope.drawCircle(SteelCityMapColors.CanvasBlack, r, center, style = halo)
                scope.drawCircle(fill, r, center)
                scope.drawCircle(accent, r, center, style = outline)
            }
            MarkerShape.SQUARE -> {
                val side = r * 1.7f
                val topLeft = Offset(x - side / 2f, y - side / 2f)
                val size = Size(side, side)
                val corner = CornerRadius(2.5f * density)
                scope.drawRoundRect(SteelCityMapColors.CanvasBlack, topLeft, size, corner, style = halo)
                scope.drawRoundRect(fill, topLeft, size, corner)
                scope.drawRoundRect(accent, topLeft, size, corner, style = outline)
            }
            MarkerShape.DIAMOND -> {
                val d = r * 1.2f
                path.rewind()
                path.moveTo(x, y - d)
                path.lineTo(x + d, y)
                path.lineTo(x, y + d)
                path.lineTo(x - d, y)
                path.close()
                drawGlyph(scope, fill, accent, halo, outline)
            }
            MarkerShape.TRIANGLE -> {
                path.rewind()
                path.moveTo(x, y - r * 1.25f)
                path.lineTo(x + r * 1.15f, y + r * 0.8f)
                path.lineTo(x - r * 1.15f, y + r * 0.8f)
                path.close()
                drawGlyph(scope, fill, accent, halo, outline)
            }
        }
    }

    private fun drawGlyph(scope: DrawScope, fill: Color, accent: Color, halo: Stroke, outline: Stroke) {
        scope.drawPath(path, SteelCityMapColors.CanvasBlack, style = halo)
        scope.drawPath(path, fill)
        scope.drawPath(path, accent, style = outline)
    }

    private fun drawCluster(scope: DrawScope, cluster: ClusterItem.Cluster, x: Float, y: Float, density: Float) {
        val accent = Color(cluster.dominantAccentArgb)
        val r = MarkerMetrics.clusterRadiusDp(cluster.count) * density
        val center = Offset(x, y)
        scope.drawCircle(accent, r * 1.4f, center, alpha = 0.16f)
        scope.drawCircle(SteelCityMapColors.SurfaceSlate, r, center)
        scope.drawCircle(accent, r, center, style = Stroke(width = 2f * density))
        val text = MarkerMetrics.formatCount(cluster.count)
        val layout = countLayouts.getOrPut(text) {
            textMeasurer.measure(
                text = AnnotatedString(text),
                style = countStyle,
                overflow = TextOverflow.Clip,
                softWrap = false,
                maxLines = 1,
            )
        }
        scope.drawText(
            textLayoutResult = layout,
            color = SteelCityMapColors.TextPrimary,
            topLeft = Offset(x - layout.size.width / 2f, y - layout.size.height / 2f),
        )
    }

    private fun drawLabel(scope: DrawScope, label: String, x: Float, y: Float, density: Float) {
        val maxWidth = (LABEL_MAX_WIDTH_DP * density).toInt()
        val layout = labelLayouts.getOrPut(label) {
            textMeasurer.measure(
                text = AnnotatedString(label),
                style = labelStyle,
                overflow = TextOverflow.Ellipsis,
                maxLines = 1,
                constraints = Constraints(maxWidth = maxWidth),
            )
        }
        val padH = 8f * density
        val padV = 4f * density
        val w = layout.size.width + padH * 2
        val h = layout.size.height + padV * 2
        val top = y + MarkerMetrics.SELECTED_RADIUS_DP * density * 1.7f
        val left = (x - w / 2f).coerceIn(0f, (scope.size.width - w).coerceAtLeast(0f))
        scope.drawRoundRect(
            color = SteelCityMapColors.SurfaceSlate,
            topLeft = Offset(left, top),
            size = Size(w, h),
            cornerRadius = CornerRadius(h / 2f),
        )
        scope.drawRoundRect(
            color = SteelCityMapColors.HairlineBorder,
            topLeft = Offset(left, top),
            size = Size(w, h),
            cornerRadius = CornerRadius(h / 2f),
            style = Stroke(width = 1f * density),
        )
        scope.drawText(
            textLayoutResult = layout,
            color = SteelCityMapColors.TextPrimary,
            topLeft = Offset(left + padH, top + padV),
        )
    }

    companion object {
        private const val MAX_CACHED_LAYOUTS = 256
        private const val LABEL_MAX_WIDTH_DP = 180f

        val DefaultCountStyle = TextStyle(fontSize = 12.sp, fontWeight = FontWeight.Bold)
        val DefaultLabelStyle = TextStyle(fontSize = 12.sp, fontWeight = FontWeight.Medium)
    }
}
