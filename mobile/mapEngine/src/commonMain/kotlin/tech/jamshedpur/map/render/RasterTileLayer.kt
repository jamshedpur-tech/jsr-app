package tech.jamshedpur.map.render

import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.unit.IntRect
import kotlin.math.roundToInt
import tech.jamshedpur.map.camera.MapProjection
import tech.jamshedpur.map.geo.TileId
import tech.jamshedpur.map.geo.TileRange
import tech.jamshedpur.map.tiles.TileSession
import tech.jamshedpur.map.tiles.TileSource

/**
 * Draws the visible tiles of a [TileSource], clipped to the source bounds. A tile that is still
 * loading is filled from the closest cached ancestor (up to [MAX_FALLBACK_LEVELS] levels up), and
 * where nothing is cached the [tech.jamshedpur.map.tiles.FallbackMapBackdrop] below shows through.
 */
internal object RasterTileLayer {
    private const val MAX_FALLBACK_LEVELS = 4

    fun draw(scope: DrawScope, source: TileSource, session: TileSession, projection: MapProjection) {
        val sourceRect = source.mercatorBounds
        val visible = projection.visibleWorldRect().intersect(sourceRect)
        if (visible == null) {
            session.setVisibleTiles(TileRange.EMPTY)
            return
        }
        val range = TileRange.covering(visible, source.tileZoomFor(projection.zoom))
        session.setVisibleTiles(range)
        val clip = projection.worldToScreen(sourceRect)
        scope.clipRect(clip.left, clip.top, clip.right, clip.bottom) {
            range.forEach { tile -> drawWithFallback(this, source, session, tile, projection) }
        }
    }

    private fun drawWithFallback(
        scope: DrawScope,
        source: TileSource,
        session: TileSession,
        tile: TileId,
        projection: MapProjection,
    ) {
        val dst = screenRect(tile, projection)
        if (session.drawTile(scope, tile, dst)) return
        var levels = 1
        while (levels <= MAX_FALLBACK_LEVELS && tile.z - levels >= source.minZoom) {
            val ancestor = tile.ancestor(levels)
            val fraction = 1f / (1 shl levels)
            val fx = (tile.x - (ancestor.x shl levels)) * fraction
            val fy = (tile.y - (ancestor.y shl levels)) * fraction
            if (session.drawTile(scope, ancestor, dst, Rect(fx, fy, fx + fraction, fy + fraction))) return
            levels++
        }
    }

    /** Tile edges are rounded independently so neighbouring tiles share edges with no seams. */
    private fun screenRect(tile: TileId, projection: MapProjection): IntRect {
        val n = (1 shl tile.z).toDouble()
        return IntRect(
            left = projection.worldToScreenX(tile.x / n).roundToInt(),
            top = projection.worldToScreenY(tile.y / n).roundToInt(),
            right = projection.worldToScreenX((tile.x + 1) / n).roundToInt(),
            bottom = projection.worldToScreenY((tile.y + 1) / n).roundToInt(),
        )
    }
}
