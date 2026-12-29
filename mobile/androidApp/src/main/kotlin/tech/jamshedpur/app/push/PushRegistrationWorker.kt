package tech.jamshedpur.app.push

import android.content.Context
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import androidx.work.workDataOf
import jsr.v1.DevicePlatform
import jsr.v1.RegisterDeviceRequest
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import tech.jamshedpur.app.BuildConfig
import tech.jamshedpur.app.JsrApplication
import tech.jamshedpur.shared.network.JsrApiClient

class PushRegistrationWorker(context: Context, params: WorkerParameters) : CoroutineWorker(context, params) {
    override suspend fun doWork(): Result {
        val app = applicationContext as JsrApplication
        val token = inputData.getString(TOKEN) ?: return Result.failure()
        val session = app.tokens.read() ?: return Result.success() // Login resubmits the current FCM token.
        val request = RegisterDeviceRequest(session.deviceId, DevicePlatform.DEVICE_PLATFORM_ANDROID_FCM, token)
        return try {
            val active = app.container
            if (active != null) {
                active.api.registerDevice(request)
            } else {
                JsrApiClient(BuildConfig.API_BASE_URL, app.tokens).use { it.registerDevice(request) }
            }
            Result.success()
        } catch (failure: Exception) {
            currentCoroutineContext().ensureActive()
            if (runAttemptCount < 4) Result.retry() else Result.failure()
        }
    }

    companion object {
        private const val TOKEN = "push_token"

        fun enqueue(context: Context, token: String) {
            val request = OneTimeWorkRequestBuilder<PushRegistrationWorker>()
                .setInputData(workDataOf(TOKEN to token))
                .setConstraints(Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
                .build()
            WorkManager.getInstance(context).enqueueUniqueWork(TOKEN, ExistingWorkPolicy.REPLACE, request)
        }
    }
}
