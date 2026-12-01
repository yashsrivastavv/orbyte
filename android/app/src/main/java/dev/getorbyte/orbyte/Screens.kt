package dev.getorbyte.orbyte

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

/** The page title row: what this tab is, and which computer it shows. */
@Composable
fun Header(title: String, live: Live, trailing: @Composable () -> Unit = {}) {
    Row(
        Modifier.fillMaxWidth().statusBarsPadding().padding(start = 20.dp, end = 12.dp, top = 12.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.headlineMedium, fontWeight = FontWeight.SemiBold)
            live.host?.let {
                Text(
                    it.name + if (live.error != null && live.state != null) " · offline" else "",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        }
        trailing()
    }
}

/** Says why the computer can't be reached, above the last known state. */
@Composable
fun ErrorBanner(live: Live) {
    val e = live.error ?: return
    Card(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp),
        colors = CardDefaults.cardColors(containerColor = Bad.copy(alpha = 0.12f)),
    ) {
        Text(e, Modifier.padding(14.dp), style = MaterialTheme.typography.bodyMedium)
    }
}

@Composable
fun Empty(title: String, text: String) {
    Column(
        Modifier.fillMaxWidth().padding(horizontal = 32.dp, vertical = 64.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Text(title, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
        Spacer(Modifier.height(6.dp))
        Text(text, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun Refreshing(live: Live, withPRs: Boolean = false, content: @Composable () -> Unit) {
    val scope = rememberCoroutineScope()
    var pulling by remember { mutableStateOf(false) }
    PullToRefreshBox(
        isRefreshing = pulling,
        onRefresh = {
            scope.launch {
                pulling = true
                live.refresh(withPRs)
                pulling = false
            }
        },
        modifier = Modifier.fillMaxSize(),
    ) { content() }
}

// ---- Inbox: everything waiting on you, with its answer one tap away.

@Composable
fun InboxScreen(live: Live, open: (Detail) -> Unit) {
    val needs = live.state?.needs.orEmpty()
    Column(Modifier.fillMaxSize()) {
        Header("Inbox", live)
        ErrorBanner(live)
        Refreshing(live) {
            LazyColumn(contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                if (live.state == null && live.error == null) {
                    item { Box(Modifier.fillMaxWidth().padding(48.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator() } }
                } else if (needs.isEmpty() && live.state != null) {
                    item { Empty("Nothing needs you", "Permission requests, questions, plans, sign-offs and PRs ready to merge show up here.") }
                }
                items(needs, key = { it.key }) { NeedCard(live, it, open) }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun NeedCard(live: Live, item: NeedItem, open: (Detail) -> Unit) {
    val scope = rememberCoroutineScope()
    val uri = LocalUriHandler.current
    var busy by remember { mutableStateOf<String?>(null) }
    var failure by remember { mutableStateOf<String?>(null) }

    fun answer(choice: String) {
        val id = item.id ?: return
        busy = choice
        scope.launch {
            failure = live.act { it.answer(id, choice) }
            busy = null
        }
    }

    val openItem: () -> Unit = {
        when {
            item.kind == "plan" -> (item.plan?.key ?: item.mission)?.let { open(Detail.PlanDetail(it)) }
            item.id != null -> open(Detail.AgentDetail(item.id))
            item.pr != null -> uri.openUri(item.pr.url)
        }
    }

    Card(
        Modifier.fillMaxWidth().clickable(onClick = openItem),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surface),
        elevation = CardDefaults.cardElevation(defaultElevation = 0.5.dp),
    ) {
        Column(Modifier.padding(16.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Avatar(item.name ?: "Core", if (item.kind == "plan") "core" else item.role)
                Spacer(Modifier.width(10.dp))
                Column(Modifier.weight(1f)) {
                    Text(
                        if (item.kind == "plan") "Plan ${item.plan?.key ?: item.mission ?: ""}" else item.name ?: "Agent",
                        fontWeight = FontWeight.SemiBold,
                    )
                    val sub = listOfNotNull(
                        Roles.label(item.role).takeIf { it.isNotEmpty() && item.kind != "plan" },
                        item.mission?.takeIf { item.kind != "plan" },
                        ago(item.at).takeIf { it.isNotEmpty() },
                    ).joinToString(" · ")
                    if (sub.isNotEmpty()) Text(sub, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                KindChip(item.kind)
            }
            Spacer(Modifier.height(10.dp))
            val body = when (item.kind) {
                "plan" -> item.plan?.summary?.ifBlank { null } ?: item.text
                "choice" -> "Asks: " + item.text
                "signoff" -> item.signOff?.summary?.ifBlank { null } ?: item.text
                else -> item.text
            }
            Text(
                body,
                maxLines = when (item.kind) { "permission" -> 6; "plan" -> 3; else -> 4 },
                overflow = TextOverflow.Ellipsis,
                style = MaterialTheme.typography.bodyMedium,
            )
            item.signOff?.let {
                Spacer(Modifier.height(4.dp))
                Text(it.line, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            failure?.let {
                Spacer(Modifier.height(6.dp))
                Text(it, color = Bad, style = MaterialTheme.typography.bodySmall)
            }
            Spacer(Modifier.height(12.dp))
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                when (item.kind) {
                    "permission" -> {
                        ActionButton("Deny", busy == "deny", danger = true) { answer("deny") }
                        ActionButton("Always", busy == "always") { answer("always") }
                        ActionButton("Allow", busy == "allow", prominent = true) { answer("allow") }
                    }
                    "choice" -> item.options.forEachIndexed { i, o ->
                        ActionButton(o, busy == "${i + 1}", prominent = i == 0) { answer("${i + 1}") }
                    }
                    "plan" -> ActionButton("Review plan", false, prominent = true, onClick = openItem)
                    "signoff" -> ActionButton("Review changes", false, prominent = true, onClick = openItem)
                    "merge" -> {
                        item.pr?.let { pr -> ActionButton("Open ${pr.kind} ${pr.ref}", false, prominent = true) { uri.openUri(pr.url) } }
                    }
                    else -> ActionButton("Open", false, onClick = openItem)
                }
            }
        }
    }
}

@Composable
fun KindChip(kind: String) {
    val (label, color) = when (kind) {
        "permission" -> "Permission" to Warn
        "question" -> "Question" to AccentSoft
        "choice" -> "Choice" to Warn
        "plan" -> "Plan" to AccentSoft
        "merge" -> "Ready" to Good
        "signoff" -> "Sign-off" to Warn
        "exited" -> "Stopped" to Bad
        else -> kind.replaceFirstChar { it.uppercase() } to MaterialTheme.colorScheme.onSurfaceVariant
    }
    Text(
        label,
        color = color,
        style = MaterialTheme.typography.labelMedium,
        modifier = Modifier
            .padding(start = 8.dp)
            .then(Modifier),
    )
}

@Composable
fun ActionButton(text: String, busy: Boolean, prominent: Boolean = false, danger: Boolean = false, onClick: () -> Unit) {
    val content: @Composable () -> Unit = {
        if (busy) CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp)
        else Text(text, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
    if (prominent) {
        Button(onClick = onClick, enabled = !busy) { content() }
    } else {
        OutlinedButton(
            onClick = onClick,
            enabled = !busy,
            colors = if (danger) ButtonDefaults.outlinedButtonColors(contentColor = Bad) else ButtonDefaults.outlinedButtonColors(),
        ) { content() }
    }
}

// ---- Crew: every agent and what it is doing.

@Composable
fun CrewScreen(live: Live, open: (Detail) -> Unit) {
    val crew = live.state?.crew.orEmpty()
    Column(Modifier.fillMaxSize()) {
        Header("Crew", live)
        ErrorBanner(live)
        Refreshing(live) {
            LazyColumn(contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (crew.isEmpty() && live.state != null) {
                    item { Empty("No agents running", "Start work from Orbyte on your computer, or ask Core.") }
                }
                items(crew, key = { it.id }) { a ->
                    Card(
                        Modifier.fillMaxWidth().clickable { open(Detail.AgentDetail(a.id)) },
                        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surface),
                    ) {
                        Row(Modifier.padding(14.dp), verticalAlignment = Alignment.CenterVertically) {
                            Avatar(a.name, a.role)
                            Spacer(Modifier.width(12.dp))
                            Column(Modifier.weight(1f)) {
                                Text(a.name, fontWeight = FontWeight.SemiBold)
                                Text(
                                    listOfNotNull(Roles.label(a.role), a.mission, a.repo?.substringAfterLast('/')).filter { it.isNotEmpty() }.joinToString(" · "),
                                    style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                StatusDot(a.status)
                                Spacer(Modifier.width(6.dp))
                                Text(
                                    Status.label(a.status),
                                    style = MaterialTheme.typography.labelMedium,
                                    color = if (a.needs) Warn else MaterialTheme.colorScheme.onSurfaceVariant,
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}

// ---- PRs: what the crew opened, grouped by what it needs next.

@Composable
fun PRsScreen(live: Live, open: (Detail) -> Unit) {
    val uri = LocalUriHandler.current
    val prs = live.prs
    Column(Modifier.fillMaxSize()) {
        Header("Pull requests", live)
        ErrorBanner(live)
        Refreshing(live, withPRs = true) {
            LazyColumn(contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (prs == null) {
                    item { Box(Modifier.fillMaxWidth().padding(48.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator() } }
                } else if (prs.isEmpty()) {
                    item { Empty("No pull requests yet", "PRs and MRs your agents open appear here, with CI and merge status.") }
                }
                PRItem.Stage.entries.forEach { stage ->
                    val group = prs.orEmpty().filter { it.stage == stage }
                    if (group.isNotEmpty()) {
                        item(key = "h-" + stage.name) {
                            Text(
                                stage.title + " · " + group.size,
                                style = MaterialTheme.typography.labelLarge,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                modifier = Modifier.padding(top = 10.dp, bottom = 2.dp, start = 4.dp),
                            )
                        }
                        items(group, key = { it.url }) { pr ->
                            Card(
                                Modifier.fillMaxWidth().clickable { uri.openUri(pr.url) },
                                colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surface),
                            ) {
                                Column(Modifier.padding(14.dp)) {
                                    Text(pr.title, fontWeight = FontWeight.Medium, maxLines = 2, overflow = TextOverflow.Ellipsis)
                                    Spacer(Modifier.height(4.dp))
                                    Text(
                                        listOfNotNull(pr.kind + " " + pr.ref, pr.repo.substringAfterLast('/').ifBlank { null }, ciLabel(pr), pr.agent.ifBlank { null }, ago(pr.at).ifBlank { null })
                                            .joinToString(" · "),
                                        style = MaterialTheme.typography.bodySmall,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                                    )
                                    if (pr.live && pr.agentId.isNotEmpty()) {
                                        Text(
                                            "Open ${pr.agent}",
                                            style = MaterialTheme.typography.labelMedium,
                                            color = MaterialTheme.colorScheme.primary,
                                            modifier = Modifier.padding(top = 8.dp).clickable { open(Detail.AgentDetail(pr.agentId)) },
                                        )
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

private fun ciLabel(pr: PRItem): String? = when {
    pr.conflict -> "merge conflict"
    pr.state != "open" -> null
    pr.ci == "passing" -> "CI passing"
    pr.ci == "failing" -> "CI failing"
    pr.ci == "pending" -> "CI running"
    pr.draft -> "draft"
    else -> null
}

/** Color used for plain secondary text. */
val Muted: Color @Composable get() = MaterialTheme.colorScheme.onSurfaceVariant
