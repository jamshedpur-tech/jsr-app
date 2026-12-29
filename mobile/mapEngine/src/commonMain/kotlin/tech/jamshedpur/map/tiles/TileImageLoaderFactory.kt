package tech.jamshedpur.map.tiles

import androidx.compose.ui.graphics.ImageBitmap
import coil3.Image
import coil3.ImageLoader
import coil3.PlatformContext

/**
 * Coil [ImageLoader] dedicated to map tiles, separate from the chat media loader so media can
 * never evict tiles (and the other way round).
 *
 * - Android: 64 MB disk cache in `cacheDir/map_tiles`, RGB_565 decoding (tiles are opaque, so
 *   this halves bitmap memory).
 * - JVM / iOS: Coil's default loader.
 *
 * Decoded bitmaps are cached by the tile layer itself (an LRU of
 * [RasterTileSource.DEFAULT_MAX_DECODED_TILES] = 32 tiles per map), so requests skip Coil's
 * memory cache.
 */
object TileImageLoaderFactory {
    const val DISK_CACHE_MAX_BYTES: Long = 64L * 1024 * 1024
    const val DISK_CACHE_DIRECTORY: String = "map_tiles"

    private var instance: ImageLoader? = null

    /**
     * Process-wide tile loader, created on first use. Two Coil disk caches must never share a
     * directory, so always go through this unless you pass your own loader to
     * [RasterTileSource]. Call from the main thread.
     */
    fun shared(context: PlatformContext): ImageLoader =
        instance ?: create(context).also { instance = it }

    /** A new loader with the platform tile configuration. Prefer [shared]. */
    fun create(context: PlatformContext): ImageLoader = createPlatformTileImageLoader(context)
}

/** Platform half of [TileImageLoaderFactory]. */
internal expect fun createPlatformTileImageLoader(context: PlatformContext): ImageLoader

/** Converts a decoded Coil image to a Compose bitmap without copying when possible. */
internal expect fun Image.toTileImageBitmap(): ImageBitmap
