package tech.jamshedpur.app.ui.media

import androidx.compose.runtime.Immutable

/**
 * UI model for one image attached to a message or pending in the composer.
 *
 * [url] is either a pre-signed R2/MinIO GET URL or a local file/content URI for a pending
 * upload. [objectKey] is the stable storage key and doubles as the disk cache key, so a
 * rotated pre-signed URL still hits the cache. [width] and [height] are the decoded pixel
 * dimensions reported by the uploader; `0` means unknown.
 *
 * [uploadProgress] is `null` once the upload has finished (or for received media) and in
 * `0f..1f` while the WorkManager WebP upload is running. [failed] marks an upload that needs
 * a manual retry.
 */
@Immutable
data class MediaAttachmentUi(
    val objectKey: String,
    val url: String,
    val contentType: String,
    val width: Int,
    val height: Int,
    val sizeBytes: Long,
    val uploadProgress: Float? = null,
    val failed: Boolean = false,
) {
    val isUploading: Boolean get() = !failed && uploadProgress != null

    val isWebp: Boolean get() = contentType.equals(MIME_WEBP, ignoreCase = true)

    /** Width / height clamped so extreme panoramas and tall screenshots stay compact. */
    val displayAspectRatio: Float
        get() = if (width > 0 && height > 0) {
            (width.toFloat() / height).coerceIn(MIN_ASPECT_RATIO, MAX_ASPECT_RATIO)
        } else {
            1f
        }

    /** Unclamped aspect ratio, used where the full image is shown (lightbox). */
    val intrinsicAspectRatio: Float
        get() = if (width > 0 && height > 0) width.toFloat() / height else 1f

    val dimensionsLabel: String?
        get() = if (width > 0 && height > 0) "$width × $height" else null

    val sizeLabel: String get() = formatByteSize(sizeBytes)

    /** Short format label such as "WebP" or "AVIF", derived from [contentType]. */
    val formatLabel: String
        get() = when (contentType.lowercase()) {
            MIME_WEBP -> "WebP"
            MIME_AVIF -> "AVIF"
            "image/jpeg", "image/jpg" -> "JPEG"
            "image/png" -> "PNG"
            "image/gif" -> "GIF"
            else -> contentType.substringAfter('/').uppercase().ifEmpty { "IMAGE" }
        }

    companion object {
        const val MIN_ASPECT_RATIO = 0.65f
        const val MAX_ASPECT_RATIO = 1.85f
        const val MIME_WEBP = "image/webp"
        const val MIME_AVIF = "image/avif"
    }
}

/** "0 KB", "184 KB", "1.4 MB". Uses 1024-based units and avoids platform formatters. */
internal fun formatByteSize(bytes: Long): String {
    val safe = bytes.coerceAtLeast(0L)
    val kib = 1024L
    val mib = kib * kib
    return if (safe < mib) {
        val kb = (safe + kib / 2) / kib
        "${if (safe > 0L) kb.coerceAtLeast(1L) else 0L} KB"
    } else {
        val tenths = (safe * 10 + mib / 2) / mib
        "${tenths / 10}.${tenths % 10} MB"
    }
}
