package tech.jamshedpur.app.media

import android.content.Context
import android.net.Uri
import androidx.work.ExistingWorkPolicy
import androidx.work.WorkInfo
import androidx.work.WorkManager
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import tech.jamshedpur.app.DataStoreTokenStorage
import tech.jamshedpur.shared.db.JsrLocalStore

// The picker, retry button and process restoration all feed the same SQLDelight queue.
internal suspend fun Context.observeUploads(store: JsrLocalStore, storage: DataStoreTokenStorage) = coroutineScope {
    val manager = WorkManager.getInstance(this@observeUploads)
    val observers = mutableMapOf<String, Job>()
    store.observePendingUploads().collect { rows ->
        val pending = rows.filter { it.state == "QUEUED" || it.state == "UPLOADING" }
        val ids = pending.mapTo(mutableSetOf()) { it.client_nonce }
        for (nonce in observers.keys - ids) {
            observers.remove(nonce)?.cancel()
            if (rows.none { it.client_nonce == nonce }) manager.cancelUniqueWork(nonce)
        }
        for (row in pending) {
            val nonce = row.client_nonce
            if (nonce in observers) continue
            observers[nonce] = launch {
                val key = try {
                    if (row.state == "QUEUED") {
                        val login = checkNotNull(storage.loginId())
                        val request = MediaUploadWorker.request(Uri.parse(row.local_uri), login)
                        withContext(Dispatchers.IO) {
                            manager.enqueueUniqueWork(nonce, ExistingWorkPolicy.KEEP, request).result.get()
                        }
                        store.transaction<Unit> { updatePendingUpload("UPLOADING", null, nonce) }
                    }
                    // A worker can finish while no activity or shared database is alive.
                    manager.getWorkInfosForUniqueWorkFlow(nonce)
                        .first { jobs -> jobs.all { it.state.isFinished } }
                        .firstOrNull { it.state == WorkInfo.State.SUCCEEDED }
                        ?.outputData?.getString("object_key")
                } catch (_: Exception) {
                    ensureActive()
                    null
                }
                store.transaction<Unit> {
                    updatePendingUpload(if (key == null) "FAILED" else "READY", key, nonce)
                }
            }
        }
    }
}
