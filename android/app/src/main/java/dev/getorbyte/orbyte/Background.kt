package dev.getorbyte.orbyte

import android.Manifest
import android.app.Application
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.NetworkType
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import java.util.concurrent.TimeUnit

class OrbyteApp : Application() {
    override fun onCreate() {
        super.onCreate()
        Alerts.channels(this)
        CheckWorker.schedule(this)
    }
}

/**
 * Tells you when something on a paired computer needs you. Android lets an
 * app check in the background about every 15 minutes; for alerts the moment
 * they happen, Orbyte can also push through ntfy (Settings on the computer).
 */
object Alerts {
    const val NEEDS = "needs"
    const val UPDATES = "updates"

    fun channels(ctx: Context) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val nm = ctx.getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(
            NotificationChannel(NEEDS, "Needs you", NotificationManager.IMPORTANCE_HIGH).apply {
                description = "An agent asks for permission, a plan or sign-off waits, a PR is ready to merge."
            }
        )
        nm.createNotificationChannel(
            NotificationChannel(UPDATES, "App updates", NotificationManager.IMPORTANCE_LOW).apply {
                description = "A newer Orbyte app is available."
            }
        )
    }

    fun allowed(ctx: Context): Boolean =
        Build.VERSION.SDK_INT < 33 ||
            ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED

    fun post(ctx: Context, id: Int, channel: String, title: String, text: String) {
        if (!allowed(ctx)) return
        val open = PendingIntent.getActivity(
            ctx, 0,
            Intent(ctx, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val n = NotificationCompat.Builder(ctx, channel)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(title)
            .setContentText(text)
            .setStyle(NotificationCompat.BigTextStyle().bigText(text))
            .setContentIntent(open)
            .setAutoCancel(true)
            .setPriority(if (channel == NEEDS) NotificationCompat.PRIORITY_HIGH else NotificationCompat.PRIORITY_LOW)
            .build()
        try {
            NotificationManagerCompat.from(ctx).notify(id, n)
        } catch (_: SecurityException) {
        }
    }

    fun title(item: NeedItem): String = when (item.kind) {
        "plan" -> "Plan ${item.plan?.key ?: item.mission ?: ""} needs your review"
        "merge" -> "${item.pr?.kind ?: "PR"} ready to merge"
        "signoff" -> "${item.name ?: "Dev"} finished: sign off?"
        "exited" -> "${item.name ?: "An agent"} stopped"
        else -> "${item.name ?: "An agent"} needs you"
    }
}

/** Every ~15 minutes: what needs you now that did not before, on each computer. */
class CheckWorker(ctx: Context, params: WorkerParameters) : CoroutineWorker(ctx, params) {
    override suspend fun doWork(): Result {
        val store = HostStore(applicationContext)
        val prefs = applicationContext.getSharedPreferences("seen", Context.MODE_PRIVATE)
        for (host in store.hosts()) {
            val api = store.api(host) ?: continue
            val state = runCatching { api.state() }.getOrNull() ?: continue
            val seenKey = "needs:" + host.id
            val seen = prefs.getStringSet(seenKey, emptySet()).orEmpty()
            val now = state.needs.map { it.key }.toSet()
            for (item in state.needs) {
                if (item.key in seen) continue
                val prefix = if (store.hosts().size > 1) host.name + ": " else ""
                Alerts.post(applicationContext, (host.id + item.key).hashCode(), Alerts.NEEDS, prefix + Alerts.title(item), item.text)
            }
            prefs.edit().putStringSet(seenKey, now).apply()
        }
        Updater.checkInBackground(applicationContext)
        return Result.success()
    }

    companion object {
        fun schedule(ctx: Context) {
            val req = PeriodicWorkRequestBuilder<CheckWorker>(15, TimeUnit.MINUTES)
                .setConstraints(Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
                .build()
            WorkManager.getInstance(ctx).enqueueUniquePeriodicWork("orbyte-check", ExistingPeriodicWorkPolicy.KEEP, req)
        }

        /** What is on screen counts as seen, so the next check does not alert it. */
        fun markSeen(ctx: Context, host: Host, needs: List<NeedItem>) {
            ctx.getSharedPreferences("seen", Context.MODE_PRIVATE).edit()
                .putStringSet("needs:" + host.id, needs.map { it.key }.toSet()).apply()
        }
    }
}
