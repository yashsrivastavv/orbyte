package dev.getorbyte.orbyte

import kotlinx.serialization.decodeFromString
import android.net.Uri
import android.os.Build
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.decodeFromJsonElement
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.IOException
import java.util.concurrent.TimeUnit

/** Why a call to the computer failed, in words for the person. */
sealed class ApiError(message: String) : Exception(message) {
    class Unpaired : ApiError("This computer no longer knows this phone. Pair it again.")
    class Unreachable(host: String) : ApiError(
        "Can't reach $host. Is Orbyte running, with its phone app on, and is this phone on the same Wi-Fi or Tailscale network?"
    )
    class Server(message: String) : ApiError(message)
}

/** Talks to one paired computer's phone app with this phone's device token. */
class Api(val host: Host, private val token: String) {
    companion object {
        val json = Json {
            ignoreUnknownKeys = true
            coerceInputValues = true
            explicitNulls = false
            isLenient = true
        }
        val http: OkHttpClient = OkHttpClient.Builder()
            .connectTimeout(8, TimeUnit.SECONDS)
            .readTimeout(15, TimeUnit.SECONDS)
            .callTimeout(20, TimeUnit.SECONDS)
            .followRedirects(false)
            .build()
        private val JSON_TYPE = "application/json".toMediaType()

        fun body(map: Map<String, Any?>): String = json.encodeToString(JsonElement.serializer(), toJson(map))

        private fun toJson(v: Any?): JsonElement = when (v) {
            null -> kotlinx.serialization.json.JsonNull
            is String -> JsonPrimitive(v)
            is Number -> JsonPrimitive(v)
            is Boolean -> JsonPrimitive(v)
            is Map<*, *> -> JsonObject(v.entries.associate { it.key.toString() to toJson(it.value) })
            is List<*> -> JsonArray(v.map { toJson(it) })
            else -> JsonPrimitive(v.toString())
        }

        fun errorMessage(raw: String): String? = runCatching {
            (json.parseToJsonElement(raw) as? JsonObject)?.get("error")?.let { (it as JsonPrimitive).content }
        }.getOrNull()
    }

    private suspend fun call(verb: String, path: String, body: Map<String, Any?>? = null): String = withContext(Dispatchers.IO) {
        val req = Request.Builder()
            .url(host.baseUrl.trimEnd('/') + "/" + path)
            .header("Cookie", "${host.cookieName}=$token")
            .header("Accept", "application/json")
            .apply {
                if (body != null) method(verb, Api.body(body).toRequestBody(JSON_TYPE)) else method(verb, null)
            }
            .build()
        val resp = try {
            http.newCall(req).execute()
        } catch (e: IOException) {
            throw ApiError.Unreachable(host.name)
        }
        resp.use {
            val text = it.body?.string().orEmpty()
            if (it.code == 401) throw ApiError.Unpaired()
            if (it.code !in 200..299) throw ApiError.Server(errorMessage(text) ?: "${host.name} answered ${it.code}.")
            text
        }
    }

    private suspend inline fun <reified T> get(path: String): T = json.decodeFromString(call("GET", path))

    suspend fun state(): CrewState = get("api/state")
    suspend fun mission(id: String): Mission = get("api/missions/${Uri.encode(id)}")
    suspend fun plan(key: String): Plan = get("api/plans/${Uri.encode(key)}")
    suspend fun prs(): List<PRItem> = get<PRList>("api/prs").prs

    suspend fun answer(id: String, choice: String) {
        call("POST", "api/missions/${Uri.encode(id)}/answer", mapOf("choice" to choice))
    }

    suspend fun send(id: String, text: String) {
        call("POST", "api/missions/${Uri.encode(id)}/send", mapOf("text" to text))
    }

    suspend fun approve(key: String): Plan = json.decodeFromString(call("POST", "api/plans/${Uri.encode(key)}/approve", emptyMap()))

    suspend fun revise(key: String, feedback: String): Plan =
        json.decodeFromString(call("POST", "api/plans/${Uri.encode(key)}/revise", mapOf("feedback" to feedback)))

    /** Approve a finished Dev's changes (send: "qa", "review") or ask for changes. */
    suspend fun signOff(id: String, action: String, send: List<String> = emptyList(), note: String = "") {
        call("POST", "api/missions/${Uri.encode(id)}/signoff", mapOf("action" to action, "send" to send, "note" to note))
    }

    /** Asks the computer to send a test on its own channels (desktop, ntfy). */
    suspend fun testNotification(): Map<String, String> {
        val obj = json.parseToJsonElement(call("POST", "api/notify/test", emptyMap())) as? JsonObject ?: return emptyMap()
        return obj.mapValues { (it.value as? JsonPrimitive)?.content ?: it.value.toString() }
    }
}

/**
 * Pairing with a computer: the QR code in Orbyte › Settings › Phone holds the
 * link http(s)://<address>/pair?code=ABCD-EFGH. The app sends the code back
 * with this phone's name and gets a device token.
 */
object Pairing {
    data class Link(val base: String, val code: String)

    class Failure(message: String) : Exception(message)

    @Serializable
    private data class Answer(
        val status: String? = null,
        val token: String? = null,
        val cookie: String? = null,
        val host: String? = null,
        val error: String? = null,
    )

    /** Reads a scanned or pasted pairing link (also orbyte://pair?url=<link>). */
    fun link(text: String): Link? {
        var uri = runCatching { Uri.parse(text.trim()) }.getOrNull() ?: return null
        if (uri.scheme == "orbyte") {
            uri = uri.getQueryParameter("url")?.let { Uri.parse(it) } ?: return null
        }
        val scheme = uri.scheme?.lowercase() ?: return null
        if (scheme != "http" && scheme != "https") return null
        val host = uri.host ?: return null
        if (uri.path != "/pair") return null
        val code = uri.getQueryParameter("code")?.takeIf { it.isNotBlank() } ?: return null
        val hostPart = if (host.contains(':') && !host.startsWith("[")) "[$host]" else host
        val base = "$scheme://$hostPart" + (if (uri.port != -1) ":${uri.port}" else "")
        return Link(base, code)
    }

    /** Pairs with the computer behind link and remembers it. */
    suspend fun pair(link: Link, store: HostStore): Host = withContext(Dispatchers.IO) {
        val name = listOf(Build.MANUFACTURER.replaceFirstChar { it.uppercase() }, Build.MODEL)
            .distinct().joinToString(" ").ifBlank { "Android phone" }
        val req = Request.Builder()
            .url(link.base + "/pair")
            .post(Api.body(mapOf("code" to link.code, "name" to name, "client" to "android")).toRequestBody("application/json".toMediaType()))
            .build()
        val resp = try {
            Api.http.newCall(req).execute()
        } catch (e: IOException) {
            throw Failure("Can't reach ${link.base}. Is this phone on the same Wi-Fi or Tailscale network as the computer?")
        }
        val raw = resp.use { it.body?.string().orEmpty() to it.code }
        val answer = runCatching { Api.json.decodeFromString<Answer>(raw.first) }.getOrNull()
        if (raw.second != 200) {
            throw Failure(answer?.error ?: "Pairing was refused (${raw.second}). Make a new code in Settings on your computer.")
        }
        val token = answer?.token
        val cookie = answer?.cookie
        if (token == null || cookie == null) {
            throw Failure("Your computer answered in a way this app doesn't understand. Update Orbyte on the computer.")
        }
        val host = Host(
            id = link.base,
            name = answer?.host ?: Uri.parse(link.base).host ?: "Computer",
            baseUrl = link.base,
            cookieName = cookie,
            paired = System.currentTimeMillis(),
        )
        store.add(host, token)
        host
    }
}

/** Decodes a JSON element as T (for tests and loose payloads). */
inline fun <reified T> JsonElement.decode(): T = Api.json.decodeFromJsonElement(this)
