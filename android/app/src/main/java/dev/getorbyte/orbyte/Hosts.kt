package dev.getorbyte.orbyte

import kotlinx.serialization.decodeFromString
import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** A computer this phone is paired with. */
@Serializable
data class Host(
    val id: String,        // the base URL, unique per computer
    val name: String,      // the computer's name, as it reported it
    val baseUrl: String,   // http(s)://address of its phone app, no trailing slash
    val cookieName: String, // the device cookie's name (orbyte_phone)
    val paired: Long,
)

/**
 * The paired computers. Names and addresses live in app preferences; each
 * device token is encrypted with a key that never leaves the Android
 * Keystore, so a copy of the app's files is not enough to act as this phone.
 */
class HostStore(context: Context) {
    private val prefs = context.applicationContext.getSharedPreferences("hosts", Context.MODE_PRIVATE)

    fun hosts(): List<Host> = prefs.getString(KEY, null)?.let {
        runCatching { Api.json.decodeFromString<List<Host>>(it) }.getOrNull()
    } ?: emptyList()

    fun add(host: Host, token: String) {
        prefs.edit()
            .putString(KEY, Api.json.encodeToString(hosts().filter { it.id != host.id } + host))
            .putString(TOKEN + host.id, Sealed.seal(token))
            .apply()
    }

    fun remove(host: Host) {
        prefs.edit()
            .putString(KEY, Api.json.encodeToString(hosts().filter { it.id != host.id }))
            .remove(TOKEN + host.id)
            .apply()
    }

    fun token(host: Host): String? = prefs.getString(TOKEN + host.id, null)?.let { Sealed.open(it) }

    fun api(host: Host): Api? = token(host)?.let { Api(host, it) }

    private companion object {
        const val KEY = "hosts"
        const val TOKEN = "token:"
    }
}

/** AES-GCM with a Keystore key: "iv.ciphertext", both base64. */
object Sealed {
    private const val ALIAS = "orbyte-device-tokens"

    private fun key(): SecretKey {
        val ks = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (ks.getKey(ALIAS, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        gen.init(
            KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build()
        )
        return gen.generateKey()
    }

    fun seal(plain: String): String {
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.ENCRYPT_MODE, key())
        val out = c.doFinal(plain.toByteArray(Charsets.UTF_8))
        return Base64.encodeToString(c.iv, Base64.NO_WRAP) + "." + Base64.encodeToString(out, Base64.NO_WRAP)
    }

    fun open(sealed: String): String? = runCatching {
        val (iv, data) = sealed.split(".", limit = 2)
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, Base64.decode(iv, Base64.NO_WRAP)))
        String(c.doFinal(Base64.decode(data, Base64.NO_WRAP)), Charsets.UTF_8)
    }.getOrNull()
}
