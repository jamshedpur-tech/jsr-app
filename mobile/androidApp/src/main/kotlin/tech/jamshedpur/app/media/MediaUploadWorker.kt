package tech.jamshedpur.app.media

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Matrix
import android.media.ExifInterface
import android.net.Uri
import android.os.Build
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.WorkerParameters
import androidx.work.workDataOf
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL
import jsr.v1.PresignMediaRequest
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import tech.jamshedpur.app.BuildConfig
import tech.jamshedpur.app.JsrApplication
import tech.jamshedpur.shared.network.ApiException
import tech.jamshedpur.shared.network.JsrApiClient
import kotlin.math.roundToInt

class MediaUploadWorker(context: Context, params: WorkerParameters) : CoroutineWorker(context, params) {
    override suspend fun doWork(): Result = withContext(Dispatchers.IO) {
        val uri = inputData.getString(SOURCE)?.let(Uri::parse) ?: return@withContext Result.failure()
        val app = applicationContext as JsrApplication
        try {
            val storage = app.tokens
            val login = inputData.getString(LOGIN) ?: return@withContext Result.failure()
            if (login != storage.loginId()) return@withContext Result.failure()
            val session = storage.read() ?: return@withContext Result.failure()
            val bytes = encode(uri) ?: return@withContext Result.failure()
            if (bytes.size !in 1..(2 shl 20)) return@withContext Result.failure()
            ensureActive()
            if (login != storage.loginId()) return@withContext Result.failure()
            val request = PresignMediaRequest(WEBP, bytes.size.toLong(), "chat")
            val active = app.container
            val signed = if (active != null && BuildConfig.MEDIA_BASE_URL == BuildConfig.API_BASE_URL) {
                active.api.presignMedia(request)
            } else {
                // In development the media service and the refresh endpoint run on different ports.
                if (session.accessExpiresAtMs <= System.currentTimeMillis() + 30_000) {
                    if (active != null) active.api.refreshTokens()
                    else JsrApiClient(BuildConfig.API_BASE_URL, storage).use { it.refreshTokens() }
                }
                JsrApiClient(BuildConfig.MEDIA_BASE_URL, storage).use { it.presignMedia(request) }
            }
            ensureActive()
            if (login != storage.loginId()) return@withContext Result.failure()
            val status = upload(signed.upload_url, bytes)
            when {
                status in 200..299 -> Result.success(workDataOf(
                    "object_key" to signed.object_key,
                    "public_url" to signed.public_url,
                ))
                else -> httpFailure(status)
            }
        } catch (error: ApiException) {
            httpFailure(error.status.value)
        } catch (_: IOException) {
            retryTransient()
        } catch (_: Exception) {
            ensureActive()
            Result.failure()
        }
    }

    private fun httpFailure(status: Int) = when (status) {
        408, 429, in 500..599 -> retryTransient()
        else -> Result.failure()
    }

    private fun retryTransient() = if (runAttemptCount < 3) Result.retry() else Result.failure()

    @Suppress("DEPRECATION")
    private fun encode(uri: Uri): ByteArray? {
        val resolver = applicationContext.contentResolver
        val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        resolver.openInputStream(uri)?.use { BitmapFactory.decodeStream(it, null, options) }
        if (options.outWidth <= 0 || options.outHeight <= 0) return null
        options.inSampleSize = 1
        val longest = maxOf(options.outWidth, options.outHeight)
        while (longest / options.inSampleSize >= MAX_EDGE * 2) options.inSampleSize *= 2
        options.inJustDecodeBounds = false
        val orientation = resolver.openInputStream(uri)?.use {
            try {
                ExifInterface(it).getAttributeInt(ExifInterface.TAG_ORIENTATION, ExifInterface.ORIENTATION_NORMAL)
            } catch (_: IOException) {
                // Older Android versions cannot read EXIF from every decodable image format.
                ExifInterface.ORIENTATION_NORMAL
            }
        } ?: return null
        val decoded = resolver.openInputStream(uri)?.use {
            BitmapFactory.decodeStream(it, null, options)
        } ?: return null
        val source = orient(decoded, orientation)
        if (source !== decoded) decoded.recycle()
        val scale = MAX_EDGE.toDouble() / maxOf(source.width, source.height)
        val scaled = if (scale >= 1) source else Bitmap.createScaledBitmap(
            source,
            (source.width * scale).roundToInt().coerceAtLeast(1),
            (source.height * scale).roundToInt().coerceAtLeast(1),
            true,
        )
        if (scaled !== source) source.recycle()
        return try {
            val format = if (Build.VERSION.SDK_INT >= 30) Bitmap.CompressFormat.WEBP_LOSSY
                else Bitmap.CompressFormat.WEBP
            val output = ByteArrayOutputStream()
            if (scaled.compress(format, 78, output)) output.toByteArray() else null
        } finally {
            scaled.recycle()
        }
    }

    private fun orient(bitmap: Bitmap, orientation: Int): Bitmap {
        val matrix = Matrix()
        when (orientation) {
            ExifInterface.ORIENTATION_FLIP_HORIZONTAL -> matrix.setScale(-1f, 1f)
            ExifInterface.ORIENTATION_ROTATE_180 -> matrix.setRotate(180f)
            ExifInterface.ORIENTATION_FLIP_VERTICAL -> matrix.setScale(1f, -1f)
            ExifInterface.ORIENTATION_TRANSPOSE -> {
                matrix.setRotate(90f)
                matrix.postScale(-1f, 1f)
            }
            ExifInterface.ORIENTATION_ROTATE_90 -> matrix.setRotate(90f)
            ExifInterface.ORIENTATION_TRANSVERSE -> {
                matrix.setRotate(-90f)
                matrix.postScale(-1f, 1f)
            }
            ExifInterface.ORIENTATION_ROTATE_270 -> matrix.setRotate(-90f)
            else -> return bitmap
        }
        return Bitmap.createBitmap(bitmap, 0, 0, bitmap.width, bitmap.height, matrix, true)
    }

    private fun upload(url: String, bytes: ByteArray): Int {
        val connection = URL(url).openConnection() as HttpURLConnection
        return try {
            connection.apply {
                instanceFollowRedirects = false
                requestMethod = "PUT"
                connectTimeout = 10_000
                readTimeout = 30_000
                doOutput = true
                setFixedLengthStreamingMode(bytes.size) // Sends Content-Length without chunking.
                setRequestProperty("Content-Type", WEBP)
                setRequestProperty("If-None-Match", "*")
            }
            connection.outputStream.use { it.write(bytes) }
            connection.responseCode
        } finally {
            connection.disconnect()
        }
    }

    companion object {
        private const val LOGIN = "login_id"
        private const val SOURCE = "local_uri"
        private const val WEBP = "image/webp"
        private const val MAX_EDGE = 1280

        fun request(uri: Uri, login: String) = OneTimeWorkRequestBuilder<MediaUploadWorker>()
            .setInputData(workDataOf(SOURCE to uri.toString(), LOGIN to login))
            .setConstraints(Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
            .build()
    }
}
