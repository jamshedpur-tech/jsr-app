package tech.jamshedpur.map.tiles

import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.FilterQuality
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntRect
import androidx.compose.ui.unit.IntSize
import coil3.ImageLoader
import coil3.PlatformContext
import coil3.request.CachePolicy
import coil3.request.ImageRequest
import coil3.request.SuccessResult
import kotlin.math.roundToInt
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.launch
import tech.jamshedpur.map.geo.GeoBounds
import tech.jamshedpur.map.geo.JamshedpurBounds
import tech.jamshedpur.map.geo.MercatorRect
import tech.jamshedpur.map.geo.TileId
import tech.jamshedpur.map.geo.TileRange

/**
 * Raster XYZ tiles (WebP/PNG) loaded through Coil 3.
 *
 * [urlTemplate] supports `{baseUrl}`, `{z}`, `{x}` and `{y}`. Publish each tile set under a
 * versioned prefix (`https://tiles.jamshedpur.tech/v3`) with an immutable one-year Cache-Control,
 * and switch versions by changing [baseUrl].
 *
 * Each map keeps up to [maxDecodedTiles] decoded bitmaps in an LRU (48 x 512 px tiles is 24 MB in
 * RGB_565). Loads for tiles that leave the viewport are cancelled.
 */
class RasterTileSource(
    val baseUrl: String,
    val urlTemplate: String = DEFAULT_URL_TEMPLATE,
    override val minZoom: Int = DEFAULT_MIN_ZOOM,
    override val maxZoom: Int = DEFAULT_MAX_ZOOM,
    override val bounds: GeoBounds = JamshedpurBounds.Bounds,
    /** Pixel size of one tile image; 512 for 256 dp tiles rendered @2x. */
    val tileSizePx: Int = DEFAULT_TILE_SIZE_PX,
    /** Optional GPU filter, see [OledColorFilter]. Leave null for tiles rendered OLED-black. */
    val colorFilter: ColorFilter? = null,
    val maxDecodedTiles: Int = DEFAULT_MAX_DECODED_TILES,
    override val attribution: String = OSM_ATTRIBUTION,
    override val attributionUrl: String = OSM_COPYRIGHT_URL,
    private val imageLoaderProvider: (PlatformContext) -> ImageLoader = TileImageLoaderFactory::shared,
) : TileSource {
    init {
        require(baseUrl.isNotBlank()) { "baseUrl must not be blank" }
        require(minZoom in 0..maxZoom) { "require 0 <= minZoom <= maxZoom" }
        require(tileSizePx > 0) { "tileSizePx must be positive" }
        require(maxDecodedTiles > 0) { "maxDecodedTiles must be positive" }
    }

    override val id: String = "raster:${urlTemplate.replace("{baseUrl}", baseUrl.trimEnd('/'))}"

    override val mercatorBounds: MercatorRect = bounds.toMercatorRect()

    fun urlFor(tile: TileId): String = urlTemplate
        .replace("{baseUrl}", baseUrl.trimEnd('/'))
        .replace("{z}", tile.z.toString())
        .replace("{x}", tile.x.toString())
        .replace("{y}", tile.y.toString())

    override fun openSession(context: TileSessionContext): TileSession =
        RasterTileSession(this, imageLoaderProvider(context.platformContext), context)

    companion object {
        const val DEFAULT_URL_TEMPLATE = "{baseUrl}/{z}/{x}/{y}.webp"
        const val DEFAULT_MIN_ZOOM = 10
        const val DEFAULT_MAX_ZOOM = 17
        const val DEFAULT_TILE_SIZE_PX = 512
        const val DEFAULT_MAX_DECODED_TILES = 48
    }
}

private class RasterTileSession(
    private val source: RasterTileSource,
    private val imageLoader: ImageLoader,
    private val context: TileSessionContext,
) : TileSession {
    private val bitmaps = TileLruCache<TileId, ImageBitmap>(source.maxDecodedTiles)
    private val loads = HashMap<TileId, Job>()

    /** Tiles that failed while visible. Retried once they leave and re-enter the viewport. */
    private val failed = HashSet<TileId>()
    private var visible: TileRange? = null
    private var closed = false

    override fun setVisibleTiles(range: TileRange) {
        if (closed || range == visible) return
        visible = range

        val iterator = loads.entries.iterator()
        while (iterator.hasNext()) {
            val (tile, job) = iterator.next()
            if (tile !in range) {
                job.cancel()
                iterator.remove()
            }
        }
        failed.retainAll { it in range }

        range.forEach { tile ->
            if (tile !in bitmaps && tile !in loads && tile !in failed) startLoad(tile)
        }
    }

    override fun isReady(tile: TileId): Boolean = tile in bitmaps

    override fun drawTile(drawScope: DrawScope, tile: TileId, dst: IntRect, srcFraction: Rect): Boolean {
        val image = bitmaps[tile] ?: return false
        if (dst.width <= 0 || dst.height <= 0) return true
        val w = image.width
        val h = image.height
        val srcLeft = (srcFraction.left * w).roundToInt().coerceIn(0, w - 1)
        val srcTop = (srcFraction.top * h).roundToInt().coerceIn(0, h - 1)
        val srcRight = (srcFraction.right * w).roundToInt().coerceIn(srcLeft + 1, w)
        val srcBottom = (srcFraction.bottom * h).roundToInt().coerceIn(srcTop + 1, h)
        drawScope.drawImage(
            image = image,
            srcOffset = IntOffset(srcLeft, srcTop),
            srcSize = IntSize(srcRight - srcLeft, srcBottom - srcTop),
            dstOffset = dst.topLeft,
            dstSize = dst.size,
            colorFilter = source.colorFilter,
            filterQuality = FilterQuality.Low,
        )
        return true
    }

    override fun close() {
        closed = true
        for (job in loads.values) job.cancel()
        loads.clear()
        bitmaps.clear()
        failed.clear()
    }

    private fun startLoad(tile: TileId) {
        // LAZY so the job is in [loads] before it can possibly complete.
        val job = context.scope.launch(start = CoroutineStart.LAZY) {
            val request = ImageRequest.Builder(context.platformContext)
                .data(source.urlFor(tile))
                .size(source.tileSizePx, source.tileSizePx)
                .memoryCachePolicy(CachePolicy.DISABLED)
                .build()
            val result = imageLoader.execute(request)
            ensureActive()
            val bitmap = (result as? SuccessResult)?.image?.let { image ->
                runCatching { image.toTileImageBitmap() }.getOrNull()
            }
            if (loads[tile] === coroutineContext[Job]) loads.remove(tile)
            if (closed) return@launch
            if (bitmap == null) {
                failed.add(tile)
            } else {
                bitmap.prepareToDraw()
                bitmaps.put(tile, bitmap)
                context.onTileReady()
            }
        }
        loads[tile] = job
        job.start()
    }
}
