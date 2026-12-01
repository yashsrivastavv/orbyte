package dev.getorbyte.orbyte

import android.Manifest
import android.content.Intent
import android.os.Build
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.launch
import java.io.File

@Composable
private fun Section(title: String, content: @Composable () -> Unit) {
    Text(
        title.uppercase(),
        style = MaterialTheme.typography.labelMedium,
        color = Muted,
        modifier = Modifier.padding(start = 20.dp, top = 18.dp, bottom = 6.dp),
    )
    Card(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surface),
    ) { Column(Modifier.padding(vertical = 4.dp)) { content() } }
}

@Composable
private fun Line(title: String, detail: String? = null, action: String? = null, danger: Boolean = false, onClick: (() -> Unit)? = null) {
    Row(
        Modifier
            .fillMaxWidth()
            .then(if (onClick != null) Modifier.clickable(onClick = onClick) else Modifier)
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text(title, color = if (danger) Bad else MaterialTheme.colorScheme.onSurface)
            if (!detail.isNullOrBlank()) Text(detail, style = MaterialTheme.typography.bodySmall, color = Muted)
        }
        if (action != null) Text(action, color = if (danger) Bad else MaterialTheme.colorScheme.primary, style = MaterialTheme.typography.labelLarge)
    }
}

@Composable
fun SettingsScreen(live: Live, pairAnother: () -> Unit) {
    val ctx = LocalContext.current
    val uri = LocalUriHandler.current
    val scope = rememberCoroutineScope()
    var forgetting by remember { mutableStateOf<Host?>(null) }
    var testResult by remember { mutableStateOf<String?>(null) }
    var notifyOn by remember { mutableStateOf(Alerts.allowed(ctx)) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(Unit) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) { notifyOn = Alerts.allowed(ctx) }
    }
    val askNotify = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { notifyOn = it }

    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(bottom = 24.dp)) {
        Header("Settings", live)

        Section("Computers") {
            live.hosts.forEachIndexed { i, h ->
                if (i > 0) HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
                Row(Modifier.fillMaxWidth().clickable { live.choose(h) }.padding(start = 4.dp, end = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                    RadioButton(selected = live.host?.id == h.id, onClick = { live.choose(h) })
                    Column(Modifier.weight(1f).padding(vertical = 10.dp)) {
                        Text(h.name, fontWeight = FontWeight.Medium)
                        Text(h.baseUrl, style = MaterialTheme.typography.bodySmall, color = Muted)
                    }
                    TextButton(onClick = { forgetting = h }) { Text("Forget", color = Bad) }
                }
            }
            HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
            Line("Pair another computer", action = "Scan", onClick = pairAnother)
        }

        Section("Notifications") {
            if (!notifyOn && Build.VERSION.SDK_INT >= 33) {
                Line("Notifications are off", "Turn them on to hear when an agent needs you.", action = "Turn on") {
                    askNotify.launch(Manifest.permission.POST_NOTIFICATIONS)
                }
            } else if (!notifyOn) {
                Line("Notifications are off", "Allow them in Android settings.", action = "Open") {
                    ctx.startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, ctx.packageName))
                }
            } else {
                Line("Checks every 15 minutes", "Android lets apps check in the background about that often. For alerts the moment they happen, set up ntfy in Orbyte › Settings › Notifications on your computer.")
            }
            HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
            Line("Send a test from the computer", testResult, action = "Send") {
                scope.launch {
                    testResult = try {
                        val r = live.api()?.testNotification().orEmpty()
                        if (r.isEmpty()) "Sent." else r.entries.joinToString(" · ") { "${it.key}: ${it.value}" }
                    } catch (e: Exception) {
                        e.message
                    }
                }
            }
        }

        UpdatesSection()

        Section("About") {
            Line("Orbyte ${Updater.current}", "Open source, runs on your own computer.", action = "getorbyte.dev") { uri.openUri("https://getorbyte.dev") }
            HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
            Line("Source and releases", action = "GitHub") { uri.openUri("https://github.com/${Updater.REPO}") }
        }
    }

    forgetting?.let { h ->
        AlertDialog(
            onDismissRequest = { forgetting = null },
            title = { Text("Forget ${h.name}?") },
            text = { Text("This phone stops getting its updates. To come back, pair again from the computer.") },
            confirmButton = { TextButton(onClick = { live.forget(h); forgetting = null }) { Text("Forget", color = Bad) } },
            dismissButton = { TextButton(onClick = { forgetting = null }) { Text("Cancel") } },
        )
    }
}

/** Check GitHub for a newer app, download it, verify it, install it. */
@Composable
private fun UpdatesSection() {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var check by remember { mutableStateOf<Updater.Check?>(null) }
    var checking by remember { mutableStateOf(false) }
    var progress by remember { mutableFloatStateOf(-1f) }
    var apk by remember { mutableStateOf<File?>(null) }
    var failure by remember { mutableStateOf<String?>(null) }

    fun runCheck() {
        checking = true
        scope.launch {
            check = Updater.check()
            checking = false
        }
    }
    LaunchedEffect(Unit) { if (!Updater.isDevBuild) runCheck() }

    Section("Updates") {
        val c = check
        when {
            checking -> Line("Checking for updates…")
            c is Updater.Check.Newer -> {
                Column(Modifier.padding(horizontal = 16.dp, vertical = 12.dp)) {
                    Text("Orbyte ${c.update.version} is available", fontWeight = FontWeight.SemiBold)
                    Text("You have ${Updater.current}.", style = MaterialTheme.typography.bodySmall, color = Muted)
                    if (c.update.notes.isNotBlank()) {
                        Spacer(Modifier.height(6.dp))
                        Text(c.update.notes, style = MaterialTheme.typography.bodySmall)
                    }
                    Spacer(Modifier.height(10.dp))
                    if (progress >= 0f && apk == null) {
                        LinearProgressIndicator(progress = { progress }, modifier = Modifier.fillMaxWidth())
                        Text("Downloading…", style = MaterialTheme.typography.bodySmall, color = Muted)
                    } else {
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            ActionButton(if (apk == null) "Download and install" else "Install", false, prominent = true) {
                                failure = null
                                val ready = apk
                                if (ready != null) {
                                    if (!Updater.canInstall(ctx)) Updater.askInstallPermission(ctx) else Updater.install(ctx, ready)
                                    return@ActionButton
                                }
                                progress = 0f
                                scope.launch {
                                    try {
                                        val file = Updater.download(ctx, c.update) { progress = it }
                                        apk = file
                                        if (!Updater.canInstall(ctx)) Updater.askInstallPermission(ctx) else Updater.install(ctx, file)
                                    } catch (e: Exception) {
                                        failure = e.message
                                    }
                                    progress = -1f
                                }
                            }
                            Spacer(Modifier.width(2.dp))
                        }
                        if (apk != null && !Updater.canInstall(ctx)) {
                            Text(
                                "Allow Orbyte to install apps in the screen that opened, then come back and tap Install.",
                                style = MaterialTheme.typography.bodySmall,
                                color = Muted,
                            )
                        }
                    }
                    failure?.let { Text(it, color = Bad, style = MaterialTheme.typography.bodySmall) }
                }
            }
            c is Updater.Check.Failed -> Line("Couldn't check for updates", c.reason, action = "Retry") { runCheck() }
            c is Updater.Check.Current -> Line("Orbyte is up to date", "Version ${Updater.current}", action = "Check") { runCheck() }
            else -> Line(
                "Version ${Updater.current}",
                if (Updater.isDevBuild) "A build from source: it doesn't update itself." else null,
                action = "Check for updates",
            ) { runCheck() }
        }
    }
}
