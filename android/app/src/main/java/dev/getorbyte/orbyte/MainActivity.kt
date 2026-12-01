package dev.getorbyte.orbyte

import android.content.Context
import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.Notifications
import androidx.compose.material.icons.filled.Person
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.Badge
import androidx.compose.material3.BadgedBox
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.delay

class MainActivity : ComponentActivity() {
    /** A pairing link this activity was opened with (orbyte://pair?url=...). */
    private val incoming = mutableStateOf<String?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        incoming.value = intent?.dataString
        setContent {
            OrbyteTheme {
                Surface(color = MaterialTheme.colorScheme.background) {
                    Root(incoming.value) { incoming.value = null }
                }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        intent.dataString?.let { incoming.value = it }
    }
}

/** Everything the screens share: the paired computers and what the chosen one reports. */
class Live(ctx: Context) {
    private val app = ctx.applicationContext
    val store = HostStore(app)
    private val prefs = app.getSharedPreferences("ui", Context.MODE_PRIVATE)

    var hosts by mutableStateOf(store.hosts())
        private set
    var hostId by mutableStateOf(prefs.getString("host", null))
        private set
    val host: Host? get() = hosts.firstOrNull { it.id == hostId } ?: hosts.firstOrNull()

    var state by mutableStateOf<CrewState?>(null)
        private set
    var prs by mutableStateOf<List<PRItem>?>(null)
        private set
    var error by mutableStateOf<String?>(null)
        private set
    var unpaired by mutableStateOf(false)
        private set
    var loading by mutableStateOf(false)
        private set

    fun api(): Api? = host?.let { store.api(it) }

    fun choose(h: Host) {
        hostId = h.id
        prefs.edit().putString("host", h.id).apply()
        state = null
        prs = null
        error = null
        unpaired = false
    }

    fun reloadHosts() {
        hosts = store.hosts()
        host?.let { choose(it) }
    }

    fun forget(h: Host) {
        store.remove(h)
        hosts = store.hosts()
        if (hostId == h.id) hosts.firstOrNull()?.let { choose(it) } ?: run { hostId = null; state = null }
    }

    suspend fun refresh(withPRs: Boolean = false) {
        val api = api() ?: return
        loading = true
        try {
            val s = api.state()
            state = s
            error = null
            unpaired = false
            host?.let { CheckWorker.markSeen(app, it, s.needs) }
            if (withPRs || prs != null) prs = api.prs()
        } catch (e: ApiError.Unpaired) {
            unpaired = true
            error = e.message
        } catch (e: Exception) {
            error = e.message
        } finally {
            loading = false
        }
    }

    /** Runs an action, then refreshes; returns what went wrong, if anything. */
    suspend fun act(block: suspend (Api) -> Unit): String? {
        val api = api() ?: return "Pair a computer first."
        return try {
            block(api)
            refresh()
            null
        } catch (e: Exception) {
            e.message ?: "Something went wrong."
        }
    }
}

enum class Tab(val title: String) { Inbox("Inbox"), Crew("Crew"), PRs("PRs"), Settings("Settings") }

/** A screen on top of the tabs. */
sealed class Detail {
    data class AgentDetail(val id: String) : Detail()
    data class PlanDetail(val key: String) : Detail()
}

@Composable
fun Root(incoming: String?, consumed: () -> Unit) {
    val ctx = LocalContext.current
    val live = remember { Live(ctx) }
    var pairing by rememberSaveable { mutableStateOf(false) }
    var pendingLink by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(incoming) {
        if (incoming != null) {
            pendingLink = incoming
            pairing = true
            consumed()
        }
    }

    if (live.hosts.isEmpty() || pairing) {
        PairScreen(
            live = live,
            link = pendingLink,
            canCancel = live.hosts.isNotEmpty(),
            done = { pairing = false; pendingLink = null },
        )
        return
    }
    Main(live, pairAnother = { pairing = true })
}

@Composable
private fun Main(live: Live, pairAnother: () -> Unit) {
    var tab by rememberSaveable { mutableStateOf(Tab.Inbox) }
    var detail by remember { mutableStateOf<Detail?>(null) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle

    // Fresh while you look at it: a light poll in the foreground only.
    LaunchedEffect(live.hostId, tab) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (true) {
                live.refresh(withPRs = tab == Tab.PRs)
                delay(if (detail == null) 4000 else 8000)
            }
        }
    }

    BackHandler(enabled = detail != null) { detail = null }
    BackHandler(enabled = detail == null && tab != Tab.Inbox) { tab = Tab.Inbox }

    when (val d = detail) {
        is Detail.AgentDetail -> {
            AgentScreen(live, d.id, back = { detail = null })
            return
        }
        is Detail.PlanDetail -> {
            PlanScreen(live, d.key, back = { detail = null })
            return
        }
        null -> {}
    }

    val open: (Detail) -> Unit = { detail = it }
    Scaffold(
        containerColor = MaterialTheme.colorScheme.background,
        bottomBar = {
            NavigationBar(containerColor = MaterialTheme.colorScheme.surface) {
                Tab.entries.forEach { t ->
                    NavigationBarItem(
                        selected = tab == t,
                        onClick = { tab = t },
                        label = { Text(t.title) },
                        icon = {
                            val n = if (t == Tab.Inbox) live.state?.needs?.size ?: 0 else 0
                            BadgedBox(badge = { if (n > 0) Badge { Text("$n") } }) {
                                Icon(
                                    when (t) {
                                        Tab.Inbox -> Icons.Filled.Notifications
                                        Tab.Crew -> Icons.Filled.Person
                                        Tab.PRs -> Icons.AutoMirrored.Filled.List
                                        Tab.Settings -> Icons.Filled.Settings
                                    },
                                    contentDescription = null,
                                )
                            }
                        },
                    )
                }
            }
        },
    ) { pad ->
        Box(Modifier.padding(pad)) {
            when (tab) {
                Tab.Inbox -> InboxScreen(live, open)
                Tab.Crew -> CrewScreen(live, open)
                Tab.PRs -> PRsScreen(live, open)
                Tab.Settings -> SettingsScreen(live, pairAnother)
            }
        }
    }
}
