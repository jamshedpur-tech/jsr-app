package tech.jamshedpur.map.tiles

import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.unit.IntRect
import coil3.PlatformContext
import kotlin.math.floor
import kotlinx.coroutines.CoroutineScope
import tech.jamshedpur.map.geo.GeoBounds
import tech.jamshedpur.map.geo.MercatorRect
import tech.jamshedpur.map.geo.TileId
import tech.jamshedpur.map.geo.TileRange

const val OSM_ATTRIBUTION = "© OpenStreetMap contributors"
const val OSM_COPYRIGHT_URL = "https://www.openstreetmap.org/copyright"

/**
 * A pyramid of XYZ tiles drawn under the markers.
 *
 * The map only talks to this interface and [TileSession]: it picks a tile zoom, tells the session
 * which tiles are visible, and asks it to draw each one (or a sub-rectangle of an ancestor while
 * the tile loads). Camera, gestures, clustering and hit testing never see the tile format, so a
 * PMTiles + MVT vector source can be added later as another implementation.
 */
interface TileSource {
    /** Stable identity, for example the URL template. */
    val id: String
    val minZoom: Int
    val maxZoom: Int

    /** Area that has tiles. Nothing is requested outside it. */
    val bounds: GeoBounds

    /** Always shown on the map. ODbL data requires the OpenStreetMap credit. */
    val attribution: String get() = OSM_ATTRIBUTION
    val attributionUrl: String get() = OSM_COPYRIGHT_URL

    val mercatorBounds: MercatorRect get() = bounds.toMercatorRect()

    /**
     * Tile zoom for a camera zoom: round to nearest, so tiles are drawn at 0.71x..1.41x their
     * native scale, then clamp to the pyramid.
     */
    fun tileZoomFor(cameraZoom: Float): Int =
        floor(cameraZoom + 0.5f).toInt().coerceIn(minZoom, maxZoom)

    /** Starts loading state for one map instance. The map calls [TileSession.close] on dispose. */
    fun openSession(context: TileSessionContext): TileSession
}

/** What a [TileSource] gets from the map that hosts it. */
class TileSessionContext(
    val platformContext: PlatformContext,
    /** Main-thread scope tied to the map's composition. Cancelled when the map leaves. */
    val scope: CoroutineScope,
    /** Call on the main thread when a tile became drawable, to schedule a redraw. */
    val onTileReady: () -> Unit,
)

/**
 * Per-map tile state. All methods run on the main thread; [setVisibleTiles] and [drawTile] run
 * inside the draw phase, so they must not write snapshot state.
 */
interface TileSession {
    /**
     * The tiles on screen this frame. Starts loads for new tiles and cancels loads for tiles that
     * left the viewport. Called every frame, so return quickly when [range] did not change.
     */
    fun setVisibleTiles(range: TileRange)

    /** True when [tile] can be drawn right now. */
    fun isReady(tile: TileId): Boolean

    /**
     * Draws the [srcFraction] part of [tile] (0..1 in tile units, the whole tile by default) into
     * [dst] screen pixels. Returns false without drawing when the tile is not ready.
     */
    fun drawTile(drawScope: DrawScope, tile: TileId, dst: IntRect, srcFraction: Rect = FULL_TILE): Boolean

    fun close()

    companion object {
        val FULL_TILE: Rect = Rect(0f, 0f, 1f, 1f)
    }
}
