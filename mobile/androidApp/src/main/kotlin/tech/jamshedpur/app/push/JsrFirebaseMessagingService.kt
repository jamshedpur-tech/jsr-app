package tech.jamshedpur.app.push

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import androidx.core.app.NotificationCompat
import com.google.firebase.FirebaseApp
import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import org.json.JSONArray
import org.json.JSONException
import tech.jamshedpur.app.MainActivity
import tech.jamshedpur.app.R

class JsrFirebaseMessagingService : FirebaseMessagingService() {
    override fun onNewToken(token: String) {
        if (FirebaseApp.initializeApp(this) != null) PushRegistrationWorker.enqueue(this, token)
    }

    override fun onMessageReceived(message: RemoteMessage) {
        if (Build.VERSION.SDK_INT >= 33 &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) return
        val data = message.data
        val channel = data["channel_id"]?.toLongOrNull()?.takeIf { it > 0 } ?: return
        val senders = data["sender_names"].orEmpty()
        val names = try {
            val array = JSONArray(senders)
            (0 until array.length()).joinToString { array.optString(it) }
        } catch (_: JSONException) {
            senders
        }
        val count = data["count"]?.toIntOrNull()?.coerceAtLeast(1) ?: 1
        val title = data["channel_name"]?.takeIf { it.isNotBlank() } ?: getString(R.string.mentions)
        val body = data["latest_body"].orEmpty()
        val preview = if (names.isBlank()) body else getString(R.string.message_preview, names, body)
        val intent = Intent(this, MainActivity::class.java)
            .setData(Uri.parse("jsr://channel/$channel"))
            .putExtra("channel_id", channel)
            .putExtra("community_id", data["community_id"]?.toLongOrNull() ?: 0L)
            .addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        val tap = PendingIntent.getActivity(this, 0, intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val manager = getSystemService(NotificationManager::class.java) ?: return
        if (Build.VERSION.SDK_INT >= 26) {
            manager.createNotificationChannel(NotificationChannel(
                MENTIONS, getString(R.string.mentions), NotificationManager.IMPORTANCE_DEFAULT,
            ))
        }
        val notification = NotificationCompat.Builder(this, MENTIONS)
            .setSmallIcon(R.drawable.ic_mention)
            .setColor(0xFFFF8A2B.toInt())
            .setContentTitle(title)
            .setContentText(preview)
            .setStyle(NotificationCompat.BigTextStyle().bigText(preview))
            .setNumber(count)
            .setContentIntent(tap)
            .setAutoCancel(true)
            .setGroup(MENTIONS)
        manager.notify(channel.toString(), 1, notification.build())
        if (manager.activeNotifications.count { it.id == 1 && it.notification.group == MENTIONS } > 1) {
            manager.notify(2, NotificationCompat.Builder(this, MENTIONS)
                .setSmallIcon(R.drawable.ic_mention)
                .setContentTitle(getString(R.string.mentions))
                .setGroup(MENTIONS)
                .setGroupSummary(true)
                .setSilent(true)
                .setContentIntent(tap)
                .setAutoCancel(true)
                .build())
        }
    }

    private companion object {
        const val MENTIONS = "jsr_mentions"
    }
}
