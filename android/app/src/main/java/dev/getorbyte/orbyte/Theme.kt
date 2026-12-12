package dev.getorbyte.orbyte

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Shapes
import androidx.compose.material3.Text
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

val Accent = Color(0xFF6D5BEF)
val AccentSoft = Color(0xFF8B7CFF)
val Good = Color(0xFF2FA66A)
val Warn = Color(0xFFE0962B)
val Bad = Color(0xFFE5484D)

private val LightColors = lightColorScheme(
    primary = Accent,
    onPrimary = Color.White,
    primaryContainer = Color(0xFFE9E6FF),
    onPrimaryContainer = Color(0xFF22186B),
    secondary = Color(0xFF4EA8FF),
    background = Color(0xFFF7F7FA),
    surface = Color(0xFFFFFFFF),
    surfaceVariant = Color(0xFFF0F0F5),
    surfaceContainer = Color(0xFFF3F3F8),
    surfaceContainerHigh = Color(0xFFECECF2),
    onSurface = Color(0xFF14161C),
    onSurfaceVariant = Color(0xFF5D6170),
    outline = Color(0xFFD8D9E2),
    outlineVariant = Color(0xFFE6E7EE),
    error = Bad,
)

private val DarkColors = darkColorScheme(
    primary = AccentSoft,
    onPrimary = Color(0xFF120C3A),
    primaryContainer = Color(0xFF2B2463),
    onPrimaryContainer = Color(0xFFE2DDFF),
    secondary = Color(0xFF4EA8FF),
    background = Color(0xFF0B0E14),
    surface = Color(0xFF12151D),
    surfaceVariant = Color(0xFF1A1E28),
    surfaceContainer = Color(0xFF151923),
    surfaceContainerHigh = Color(0xFF1C2130),
    onSurface = Color(0xFFE9EAF0),
    onSurfaceVariant = Color(0xFF9CA1B3),
    outline = Color(0xFF2A2F3E),
    outlineVariant = Color(0xFF222634),
    error = Bad,
)

@Composable
fun OrbyteTheme(content: @Composable () -> Unit) {
    MaterialTheme(
        colorScheme = if (isSystemInDarkTheme()) DarkColors else LightColors,
        shapes = Shapes(
            small = RoundedCornerShape(10.dp),
            medium = RoundedCornerShape(14.dp),
            large = RoundedCornerShape(18.dp),
        ),
        content = content,
    )
}

/** A round initial in the agent's role color, as on the desktop board. */
@Composable
fun Avatar(name: String, role: String?, size: Dp = 34.dp, portrait: Boolean = true) {
    // Crew members show their portrait and Core the Orbyte mark, as on the
    // desktop; a role on its own (a plan's tasks) keeps its letter.
    if (portrait && name.isNotEmpty() && (role ?: "dev") in setOf("dev", "qa", "review")) {
        Image(
            painterResource(Portraits.drawable(name)), contentDescription = null,
            modifier = Modifier.size(size).clip(CircleShape), contentScale = ContentScale.Crop,
        )
        return
    }
    if (role == "core") {
        Image(
            painterResource(R.drawable.ic_mark), contentDescription = null,
            modifier = Modifier.size(size).clip(CircleShape), contentScale = ContentScale.Crop,
        )
        return
    }
    val color = when (role) {
        "qa" -> Color(0xFF2FA66A)
        "review" -> Color(0xFFE0962B)
        "core" -> Color(0xFF8B7CFF)
        else -> Color(0xFF4EA8FF)
    }
    Box(
        Modifier.size(size).clip(CircleShape).background(color.copy(alpha = 0.18f)),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            name.take(1).uppercase(),
            color = color,
            fontWeight = FontWeight.SemiBold,
            fontSize = (size.value * 0.42f).sp,
        )
    }
}

/** A small colored dot for an agent's status. */
@Composable
fun StatusDot(status: String, size: Dp = 8.dp) {
    val color = when (status) {
        "needs_input", "sign_off" -> Warn
        "ci_failed", "merge_conflict" -> Bad
        "working", "starting", "ci_pending" -> AccentSoft
        "pr_ready", "merged", "done" -> Good
        else -> MaterialTheme.colorScheme.outline
    }
    Box(Modifier.size(size).clip(CircleShape).background(color))
}

/**
 * A crew member's portrait (res/drawable-nodpi/crew_01..30), the same one the
 * desktop shows: the default names have their own, any other name gets one by
 * its hash (FNV-1a over the lowercase name, as in the desktop's app.js).
 */
object Portraits {
    private val all = intArrayOf(
        R.drawable.crew_01,
        R.drawable.crew_02,
        R.drawable.crew_03,
        R.drawable.crew_04,
        R.drawable.crew_05,
        R.drawable.crew_06,
        R.drawable.crew_07,
        R.drawable.crew_08,
        R.drawable.crew_09,
        R.drawable.crew_10,
        R.drawable.crew_11,
        R.drawable.crew_12,
        R.drawable.crew_13,
        R.drawable.crew_14,
        R.drawable.crew_15,
        R.drawable.crew_16,
        R.drawable.crew_17,
        R.drawable.crew_18,
        R.drawable.crew_19,
        R.drawable.crew_20,
        R.drawable.crew_21,
        R.drawable.crew_22,
        R.drawable.crew_23,
        R.drawable.crew_24,
        R.drawable.crew_25,
        R.drawable.crew_26,
        R.drawable.crew_27,
        R.drawable.crew_28,
        R.drawable.crew_29,
        R.drawable.crew_30,
    )
    private val byName = mapOf(
        "forge" to 1, "anvil" to 4, "atlas" to 3, "bolt" to 23, "rivet" to 14,
        "sentry" to 7, "probe" to 6, "warden" to 18, "lens" to 10, "prism" to 17, "optic" to 5,
    )

    fun number(name: String): Int {
        val key = name.lowercase()
        byName[key]?.let { return it }
        var x = 2166136261L
        var i = 0
        while (i < key.length) {
            val cp = key.codePointAt(i)
            x = ((x xor cp.toLong()) * 16777619L) and 0xFFFFFFFFL
            i += Character.charCount(cp)
        }
        return (x % 30).toInt() + 1
    }

    fun drawable(name: String): Int = all[number(name) - 1]
}
