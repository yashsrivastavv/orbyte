package dev.getorbyte.orbyte

import kotlinx.serialization.decodeFromString
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import okhttp3.Request
import java.io.File
import java.io.IOException
import java.security.MessageDigest

/**
 * In-app updates from GitHub Releases: the app checks the latest release,
 * downloads orbyte-android.apk, checks it against the release's SHA256SUMS,
 * and hands it to Android's installer. Android itself refuses an APK signed
 * with a different key, so only Orbyte's own builds can update the app.
 */
object Updater {
    const val REPO = "yashsrivastavv/orbyte"
    const val ASSET = "orbyte-android.apk"
    const val RELEASES = "https://github.com/$REPO/releases"

    @Serializable
    private data class Release(
        @SerialName("tag_name") val tag: String = "",
        @SerialName("html_url") val url: String = "",
        val body: String = "",
        val assets: List<Asset> = emptyList(),
    )

    @Serializable
    private data class Asset(
        val name: String = "",
        @SerialName("browser_download_url") val download: String = "",
        val size: Long = 0,
    )

    data class Available(val version: String, val notes: String, val apkUrl: String, val sumsUrl: String?, val size: Long, val page: String)

    sealed class Check {
        data object Current : Check()
        data class Newer(val update: Available) : Check()
        data class Failed(val reason: String) : Check()
    }

    val current: String get() = BuildConfig.VERSION_NAME

    /** True for a build made from source (no release version): it never updates itself on its own. */
    val isDevBuild: Boolean get() = current.startsWith("0.0.0") || current.endsWith("-debug")

    suspend fun check(): Check = withContext(Dispatchers.IO) {
        val req = Request.Builder()
            .url("https://api.github.com/repos/$REPO/releases/latest")
            .header("Accept", "application/vnd.github+json")
            .header("User-Agent", "Orbyte-Android/$current")
            .build()
        try {
            Api.http.newCall(req).execute().use { resp ->
                if (!resp.isSuccessful) return@withContext Check.Failed("GitHub answered ${resp.code}.")
                val r = Api.json.decodeFromString<Release>(resp.body?.string().orEmpty())
                val version = r.tag.removePrefix("v")
                val apk = r.assets.firstOrNull { it.name == ASSET }
                    ?: return@withContext Check.Failed("The latest release ($version) has no Android app yet.")
                if (!newer(version, current)) return@withContext Check.Current
                Check.Newer(
                    Available(
                        version, whatsNew(r.body), apk.download,
                        r.assets.firstOrNull { it.name == "SHA256SUMS" }?.download, apk.size, r.url.ifBlank { RELEASES },
                    )
                )
            }
        } catch (e: IOException) {
            Check.Failed("Can't reach GitHub.")
        } catch (e: Exception) {
            Check.Failed(e.message ?: "The release could not be read.")
        }
    }

    /** The "What's new" part of the release notes, at most a few lines. */
    private fun whatsNew(body: String): String {
        val lines = body.lines()
        val start = lines.indexOfFirst { it.trim().lowercase().startsWith("## what") }
        val section = if (start >= 0) lines.drop(start + 1).takeWhile { !it.startsWith("## ") } else lines
        return section.map { it.trim() }.filter { it.isNotEmpty() }.take(8).joinToString("\n")
    }

    /** Semantic version order: 0.3.10 > 0.3.9; a pre-release sorts before its release. */
    fun newer(a: String, b: String): Boolean {
        fun parts(v: String): Pair<List<Int>, String> {
            val core = v.removePrefix("v").substringBefore('+')
            val pre = core.substringAfter('-', "")
            val nums = core.substringBefore('-').split('.').map { it.toIntOrNull() ?: 0 }
            return (nums + listOf(0, 0, 0)).take(3) to pre
        }
        val (na, pa) = parts(a)
        val (nb, pb) = parts(b)
        for (i in 0 until 3) if (na[i] != nb[i]) return na[i] > nb[i]
        if (pa == pb) return false
        if (pa.isEmpty()) return true
        if (pb.isEmpty()) return false
        return pa > pb
    }

    /** Downloads and verifies the APK; returns the file ready to install. */
    suspend fun download(ctx: Context, u: Available, progress: (Float) -> Unit): File = withContext(Dispatchers.IO) {
        val dir = File(ctx.cacheDir, "updates").apply { mkdirs() }
        dir.listFiles()?.forEach { it.delete() }
        val out = File(dir, "orbyte-${u.version}.apk")
        val want = u.sumsUrl?.let { sumFor(it) }
            ?: throw IOException("The release has no SHA256SUMS, so the download can't be checked.")
        val digest = MessageDigest.getInstance("SHA-256")
        Api.http.newBuilder().readTimeout(60, java.util.concurrent.TimeUnit.SECONDS).callTimeout(0, java.util.concurrent.TimeUnit.SECONDS).build()
            .newCall(Request.Builder().url(u.apkUrl).header("User-Agent", "Orbyte-Android/$current").build())
            .execute().use { resp ->
                if (!resp.isSuccessful) throw IOException("Download failed (${resp.code}).")
                val body = resp.body ?: throw IOException("Empty download.")
                val total = body.contentLength().takeIf { it > 0 } ?: u.size
                body.byteStream().use { input ->
                    out.outputStream().use { output ->
                        val buf = ByteArray(64 * 1024)
                        var done = 0L
                        while (true) {
                            val n = input.read(buf)
                            if (n < 0) break
                            output.write(buf, 0, n)
                            digest.update(buf, 0, n)
                            done += n
                            if (total > 0) progress((done.toFloat() / total).coerceIn(0f, 1f))
                        }
                    }
                }
            }
        val got = digest.digest().joinToString("") { "%02x".format(it) }
        if (!got.equals(want, ignoreCase = true)) {
            out.delete()
            throw IOException("The download doesn't match the release's checksum, so it was thrown away.")
        }
        out
    }

    private fun sumFor(url: String): String? {
        Api.http.newCall(Request.Builder().url(url).header("User-Agent", "Orbyte-Android/$current").build()).execute().use { resp ->
            if (!resp.isSuccessful) return null
            return resp.body?.string().orEmpty().lines()
                .map { it.trim().split(Regex("\\s+")) }
                .firstOrNull { it.size >= 2 && it.last().removePrefix("*") == ASSET }
                ?.first()
        }
    }

    /** Whether Android lets Orbyte install apps (asked once, in system Settings). */
    fun canInstall(ctx: Context): Boolean =
        Build.VERSION.SDK_INT < Build.VERSION_CODES.O || ctx.packageManager.canRequestPackageInstalls()

    fun askInstallPermission(ctx: Context) {
        ctx.startActivity(
            Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:" + ctx.packageName))
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        )
    }

    /** Opens Android's installer on the downloaded APK. */
    fun install(ctx: Context, apk: File) {
        val uri = FileProvider.getUriForFile(ctx, ctx.packageName + ".files", apk)
        val intent = Intent(Intent.ACTION_VIEW)
            .setDataAndType(uri, "application/vnd.android.package-archive")
            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
        try {
            ctx.startActivity(intent)
        } catch (_: ActivityNotFoundException) {
            ctx.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(RELEASES)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        }
    }

    /** At most once a day from the background check: tell about a new version. */
    suspend fun checkInBackground(ctx: Context) {
        if (isDevBuild) return
        val prefs = ctx.getSharedPreferences("updates", Context.MODE_PRIVATE)
        val now = System.currentTimeMillis()
        if (now - prefs.getLong("checked", 0) < 24 * 3600 * 1000L) return
        prefs.edit().putLong("checked", now).apply()
        val r = check()
        if (r is Check.Newer && prefs.getString("told", null) != r.update.version) {
            prefs.edit().putString("told", r.update.version).apply()
            Alerts.post(ctx, 7001, Alerts.UPDATES, "Orbyte ${r.update.version} is available", "Open Orbyte › Settings to update.")
        }
    }
}
