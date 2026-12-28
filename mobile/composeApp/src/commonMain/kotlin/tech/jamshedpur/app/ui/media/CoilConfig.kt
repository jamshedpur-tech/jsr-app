package tech.jamshedpur.app.ui.media

import androidx.compose.runtime.Composable
import coil3.ComponentRegistry
import coil3.ImageLoader
import coil3.PlatformContext
import coil3.compose.setSingletonImageLoaderFactory
import coil3.disk.DiskCache
import coil3.memory.MemoryCache
import coil3.request.crossfade
import coil3.util.DebugLogger
import okio.FileSystem
import okio.Path

/**
 * Coil 3 configuration shared by every platform.
 *
 * Decoding is platform-native: Android uses BitmapFactory/ImageDecoder (WebP on all API levels,
 * AVIF on API 31+), iOS and desktop use Skia (WebP). Remote `https://` URLs need a network
 * fetcher (`coil-network-ktor3` or `coil-network-okhttp`); register it through [components]
 * from the platform host, together with [ACCEPT_HEADER] so R2/Cloudflare can serve AVIF/WebP.
 */
object JsrImageLoader {
    /** Share of the app's available memory given to decoded bitmaps. */
    const val MEMORY_CACHE_PERCENT = 0.15

    /** Hard cap for the encoded-bytes disk cache. */
    const val DISK_CACHE_MAX_BYTES = 100L * 1024 * 1024

    const val CROSSFADE_MILLIS = 180

    const val DISK_CACHE_DIRECTORY = "jsr_image_cache"

    /** Accept header for the network fetcher: prefer AVIF, then WebP. */
    const val ACCEPT_HEADER = "image/avif,image/webp,image/*;q=0.8"

    /** Formats the chat renders inline. Anything else is treated as a generic file. */
    val InlineImageTypes: Set<String> = setOf(
        MediaAttachmentUi.MIME_WEBP,
        MediaAttachmentUi.MIME_AVIF,
        "image/jpeg",
        "image/png",
        "image/gif",
    )

    fun isInlineImage(contentType: String): Boolean = contentType.lowercase() in InlineImageTypes

    /**
     * Builds the app image loader. Call it once per process (for example through
     * [InstallJsrImageLoader]): two [DiskCache] instances must never share a directory.
     *
     * [cacheDirectory] defaults to the system temp directory, which on Android resolves to the
     * app's `cacheDir`, so the OS may evict it under storage pressure.
     */
    fun newImageLoader(
        context: PlatformContext,
        cacheDirectory: Path = FileSystem.SYSTEM_TEMPORARY_DIRECTORY / DISK_CACHE_DIRECTORY,
        debugLogging: Boolean = false,
        components: ComponentRegistry.Builder.() -> Unit = {},
    ): ImageLoader {
        val builder = ImageLoader.Builder(context)
            .memoryCache {
                MemoryCache.Builder()
                    .maxSizePercent(context, MEMORY_CACHE_PERCENT)
                    .build()
            }
            .diskCache {
                DiskCache.Builder()
                    .directory(cacheDirectory)
                    .maxSizeBytes(DISK_CACHE_MAX_BYTES)
                    .build()
            }
            .crossfade(CROSSFADE_MILLIS)
            .components(components)
        if (debugLogging) builder.logger(DebugLogger())
        return builder.build()
    }
}

/**
 * Registers [JsrImageLoader.newImageLoader] as Coil's singleton. Place it at the root of the
 * composition, before any `AsyncImage` runs. Coil invokes the factory at most once.
 */
@Composable
fun InstallJsrImageLoader(
    debugLogging: Boolean = false,
    components: ComponentRegistry.Builder.() -> Unit = {},
) {
    setSingletonImageLoaderFactory { context ->
        JsrImageLoader.newImageLoader(
            context = context,
            debugLogging = debugLogging,
            components = components,
        )
    }
}
