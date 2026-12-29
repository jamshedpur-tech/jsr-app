package tech.jamshedpur.map.tiles

import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import coil3.BitmapImage
import coil3.Image
import coil3.ImageLoader
import coil3.PlatformContext
import coil3.disk.DiskCache
import coil3.request.allowRgb565
import coil3.toBitmap
import okio.Path.Companion.toOkioPath

internal actual fun createPlatformTileImageLoader(context: PlatformContext): ImageLoader {
    val appContext = context.applicationContext
    return ImageLoader.Builder(appContext)
        .diskCache {
            DiskCache.Builder()
                .directory(appContext.cacheDir.resolve(TileImageLoaderFactory.DISK_CACHE_DIRECTORY).toOkioPath())
                .maxSizeBytes(TileImageLoaderFactory.DISK_CACHE_MAX_BYTES)
                .build()
        }
        .allowRgb565(true)
        .build()
}

// BitmapImage.bitmap keeps the decoded RGB_565 config; Image.toBitmap() would redraw into
// ARGB_8888 and double the memory.
internal actual fun Image.toTileImageBitmap(): ImageBitmap =
    ((this as? BitmapImage)?.bitmap ?: toBitmap()).asImageBitmap()
