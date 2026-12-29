package tech.jamshedpur.map.tiles

import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asComposeImageBitmap
import coil3.BitmapImage
import coil3.Image
import coil3.ImageLoader
import coil3.PlatformContext
import coil3.toBitmap

internal actual fun createPlatformTileImageLoader(context: PlatformContext): ImageLoader =
    ImageLoader.Builder(context).build()

internal actual fun Image.toTileImageBitmap(): ImageBitmap =
    ((this as? BitmapImage)?.bitmap ?: toBitmap()).asComposeImageBitmap()
