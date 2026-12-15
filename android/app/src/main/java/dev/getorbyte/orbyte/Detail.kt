package dev.getorbyte.orbyte

import androidx.compose.foundation.background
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
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.Send
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

@Composable
private fun TopBar(title: String, subtitle: String?, back: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().statusBarsPadding().padding(horizontal = 4.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        IconButton(onClick = back) { Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = "Back") }
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (!subtitle.isNullOrBlank()) Text(subtitle, style = MaterialTheme.typography.bodySmall, color = Muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

// ---- One agent: its conversation, what it needs, and a box to message it.

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun AgentScreen(live: Live, id: String, back: () -> Unit) {
    val scope = rememberCoroutineScope()
    var mission by remember { mutableStateOf<Mission?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var draft by remember { mutableStateOf("") }
    var sending by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf<String?>(null) }
    val list = rememberLazyListState()

    suspend fun load() {
        val api = live.api() ?: return
        try {
            mission = api.mission(id)
            error = null
        } catch (e: Exception) {
            error = e.message
        }
    }
    LaunchedEffect(id) {
        while (true) {
            load()
            delay(3000)
        }
    }
    val chat = mission?.chat.orEmpty()
    LaunchedEffect(chat.size) { if (chat.isNotEmpty()) list.animateScrollToItem(chat.size - 1) }

    val m = mission
    Column(Modifier.fillMaxSize().imePadding()) {
        TopBar(
            m?.agent?.name ?: "Agent",
            m?.let { listOfNotNull(Roles.label(it.agent.role), it.agent.mission, Status.label(it.agent.status)).filter { s -> s.isNotEmpty() }.joinToString(" · ") },
            back,
        )
        error?.let { Text(it, color = Bad, modifier = Modifier.padding(horizontal = 16.dp, vertical = 4.dp), style = MaterialTheme.typography.bodySmall) }
        if (m == null) {
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { if (error == null) CircularProgressIndicator() }
            return@Column
        }

        LazyColumn(
            Modifier.weight(1f).fillMaxWidth(),
            state = list,
            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (chat.isEmpty()) item { Empty("No conversation yet", "It appears here once the agent has started.") }
            // Keyed by place in the whole conversation, so a row stays the
            // same row as new ones push the tail along.
            val start = m.chatStart
            itemsIndexed(chat, key = { i, _ -> start + i }) { _, c -> ChatRow(c) }
        }

        // What it needs from you sits right above the message box.
        val answer: (String) -> Unit = { choice ->
            busy = choice
            scope.launch {
                error = live.act { it.answer(id, choice) }
                load()
                busy = null
            }
        }
        val asking = m.asking
        when {
            asking != null -> NeedPanel("Asks: " + asking.question) {
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    asking.options.forEachIndexed { i, o -> ActionButton(o, busy == "${i + 1}", prominent = i == 0) { answer("${i + 1}") } }
                }
            }
            m.signOff != null -> SignOffPanel(live, id, m) { scope.launch { load() } }
            m.agent.status == "needs_input" && !m.attention.isNullOrBlank() -> NeedPanel(m.attention) {
                if (m.activity == "blocked") {
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        ActionButton("Deny", busy == "deny", danger = true) { answer("deny") }
                        ActionButton("Always", busy == "always") { answer("always") }
                        ActionButton("Allow", busy == "allow", prominent = true) { answer("allow") }
                    }
                }
            }
        }

        HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
        Row(
            Modifier.fillMaxWidth().navigationBarsPadding().padding(10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            OutlinedTextField(
                value = draft,
                onValueChange = { draft = it },
                modifier = Modifier.weight(1f),
                placeholder = { Text("Message ${m.agent.name}") },
                maxLines = 5,
                shape = RoundedCornerShape(20.dp),
            )
            Spacer(Modifier.width(6.dp))
            IconButton(
                enabled = draft.isNotBlank() && !sending,
                onClick = {
                    val text = draft.trim()
                    sending = true
                    scope.launch {
                        val e = live.act { it.send(id, text) }
                        if (e == null) draft = "" else error = e
                        sending = false
                        load()
                    }
                },
            ) {
                if (sending) CircularProgressIndicator(Modifier.width(20.dp), strokeWidth = 2.dp)
                else Icon(Icons.AutoMirrored.Filled.Send, contentDescription = "Send", tint = MaterialTheme.colorScheme.primary)
            }
        }
    }
}

@Composable
private fun NeedPanel(text: String, actions: @Composable () -> Unit) {
    Card(
        Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp),
        colors = CardDefaults.cardColors(containerColor = Warn.copy(alpha = 0.12f)),
    ) {
        Column(Modifier.padding(14.dp)) {
            Text(text, style = MaterialTheme.typography.bodyMedium, maxLines = 8, overflow = TextOverflow.Ellipsis)
            Spacer(Modifier.height(10.dp))
            actions()
        }
    }
}

@Composable
private fun ChatRow(c: ChatItem) {
    when (c.kind) {
        "user" -> {
            Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.End) {
                if (!c.from.isNullOrBlank() && c.from != "You") {
                    Text("From ${c.from}", style = MaterialTheme.typography.labelSmall, color = Muted, modifier = Modifier.padding(bottom = 2.dp, end = 4.dp))
                }
                Text(
                    c.text.orEmpty(),
                    Modifier
                        .clip(RoundedCornerShape(16.dp))
                        .background(MaterialTheme.colorScheme.primaryContainer)
                        .padding(horizontal = 12.dp, vertical = 9.dp),
                    color = MaterialTheme.colorScheme.onPrimaryContainer,
                    style = MaterialTheme.typography.bodyMedium,
                    maxLines = 30,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        "assistant" -> Text(c.text.orEmpty(), style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(horizontal = 4.dp))
        "tool" -> Row(
            Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp)).background(MaterialTheme.colorScheme.surfaceVariant).padding(horizontal = 10.dp, vertical = 7.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                c.tool.orEmpty(),
                style = MaterialTheme.typography.labelMedium,
                fontWeight = FontWeight.SemiBold,
                color = if (c.error) Bad else MaterialTheme.colorScheme.onSurface,
            )
            Spacer(Modifier.width(8.dp))
            Text(
                c.input.orEmpty(),
                style = MaterialTheme.typography.bodySmall,
                fontFamily = FontFamily.Monospace,
                color = Muted,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            if (!c.done) {
                Spacer(Modifier.width(6.dp))
                CircularProgressIndicator(Modifier.width(12.dp), strokeWidth = 1.5.dp)
            }
        }
        else -> Text(
            c.text.orEmpty(),
            style = MaterialTheme.typography.labelSmall,
            color = Muted,
            modifier = Modifier.fillMaxWidth().padding(vertical = 2.dp),
        )
    }
}

/** A finished Dev's changes: approve (and send to QA / Review) or ask for changes. */
@Composable
private fun SignOffPanel(live: Live, id: String, m: Mission, reload: () -> Unit) {
    val s = m.signOff ?: return
    val scope = rememberCoroutineScope()
    var qa by remember { mutableStateOf("qa" in m.checks) }
    var review by remember { mutableStateOf("review" in m.checks) }
    var note by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf<String?>(null) }
    var failure by remember { mutableStateOf<String?>(null) }

    fun send(action: String) {
        if (action == "changes" && note.isBlank()) {
            failure = "Write what should change."
            return
        }
        busy = action
        scope.launch {
            val to = listOfNotNull("qa".takeIf { qa }, "review".takeIf { review })
            failure = live.act { it.signOff(id, action, to, note.trim()) }
            busy = null
            reload()
        }
    }

    Card(
        Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp),
        colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerHigh),
    ) {
        Column(Modifier.padding(14.dp)) {
            Text("Finished: review the changes", fontWeight = FontWeight.SemiBold)
            Text(s.line, style = MaterialTheme.typography.bodySmall, color = Muted)
            s.summary?.takeIf { it.isNotBlank() }?.let {
                Spacer(Modifier.height(6.dp))
                Text(it, style = MaterialTheme.typography.bodyMedium, maxLines = 6, overflow = TextOverflow.Ellipsis)
            }
            if (s.files.isNotEmpty()) {
                Spacer(Modifier.height(6.dp))
                s.files.take(6).forEach { f ->
                    Text(
                        "${f.path}  +${f.added} −${f.deleted}",
                        style = MaterialTheme.typography.bodySmall,
                        fontFamily = FontFamily.Monospace,
                        color = Muted,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                if (s.files.size > 6) Text("and ${s.files.size - 6} more", style = MaterialTheme.typography.bodySmall, color = Muted)
            }
            m.inPlan?.let { Text("Part of plan $it, which carries on once you approve.", style = MaterialTheme.typography.bodySmall, color = Muted) }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Checkbox(checked = qa, onCheckedChange = { qa = it })
                Text("QA tests it")
                Spacer(Modifier.width(10.dp))
                Checkbox(checked = review, onCheckedChange = { review = it })
                Text("Review")
            }
            OutlinedTextField(
                value = note,
                onValueChange = { note = it },
                modifier = Modifier.fillMaxWidth(),
                placeholder = { Text("Notes (required to ask for changes)") },
                maxLines = 4,
            )
            failure?.let { Text(it, color = Bad, style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 4.dp)) }
            Spacer(Modifier.height(8.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                ActionButton("Ask for changes", busy == "changes") { send("changes") }
                ActionButton("Approve", busy == "approve", prominent = true) { send("approve") }
            }
        }
    }
}

// ---- A plan Core proposed: its tasks, approve or revise.

@Composable
fun PlanScreen(live: Live, key: String, back: () -> Unit) {
    val scope = rememberCoroutineScope()
    var plan by remember { mutableStateOf<Plan?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var feedback by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(key) {
        while (true) {
            val api = live.api() ?: break
            try {
                plan = api.plan(key)
                error = null
            } catch (e: Exception) {
                error = e.message
            }
            delay(5000)
        }
    }
    val p = plan
    Column(Modifier.fillMaxSize().imePadding()) {
        TopBar("Plan $key", p?.let { listOf(it.status.replaceFirstChar { c -> c.uppercase() }, it.repo.substringAfterLast('/')).filter { s -> s.isNotEmpty() }.joinToString(" · ") }, back)
        error?.let { Text(it, color = Bad, modifier = Modifier.padding(horizontal = 16.dp), style = MaterialTheme.typography.bodySmall) }
        if (p == null) {
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { if (error == null) CircularProgressIndicator() }
            return@Column
        }
        LazyColumn(
            Modifier.weight(1f),
            contentPadding = PaddingValues(16.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            item { Text(p.summary, style = MaterialTheme.typography.bodyLarge) }
            itemsIndexed(p.tasks) { i, t ->
                Card(colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.surface)) {
                    Column(Modifier.padding(14.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Avatar(Roles.label(t.role), t.role, size = 26.dp, portrait = false)
                            Spacer(Modifier.width(8.dp))
                            Text("${i + 1}. ${t.title}", fontWeight = FontWeight.SemiBold, modifier = Modifier.weight(1f))
                            Text(t.status.replaceFirstChar { it.uppercase() }, style = MaterialTheme.typography.labelMedium, color = Muted)
                        }
                        if (t.prompt.isNotBlank()) {
                            Spacer(Modifier.height(6.dp))
                            Text(t.prompt, style = MaterialTheme.typography.bodySmall, color = Muted, maxLines = 6, overflow = TextOverflow.Ellipsis)
                        }
                        t.note?.takeIf { it.isNotBlank() }?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = Warn) }
                    }
                }
            }
        }
        if (p.status == "proposed") {
            Column(Modifier.fillMaxWidth().navigationBarsPadding().padding(12.dp)) {
                OutlinedTextField(
                    value = feedback,
                    onValueChange = { feedback = it },
                    modifier = Modifier.fillMaxWidth(),
                    placeholder = { Text("What should Core change? (to revise)") },
                    maxLines = 4,
                )
                Spacer(Modifier.height(8.dp))
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    ActionButton("Revise", busy == "revise") {
                        if (feedback.isBlank()) {
                            error = "Write what Core should change."
                            return@ActionButton
                        }
                        busy = "revise"
                        scope.launch {
                            try {
                                plan = live.api()?.revise(key, feedback.trim())
                                feedback = ""
                            } catch (e: Exception) {
                                error = e.message
                            }
                            busy = null
                        }
                    }
                    ActionButton("Approve and start", busy == "approve", prominent = true) {
                        busy = "approve"
                        scope.launch {
                            try {
                                plan = live.api()?.approve(key)
                                live.refresh()
                            } catch (e: Exception) {
                                error = e.message
                            }
                            busy = null
                        }
                    }
                }
            }
        } else if (p.tasks.any { it.session != null }) {
            Text(
                "Open the crew to follow each task.",
                style = MaterialTheme.typography.bodySmall,
                color = Muted,
                modifier = Modifier.navigationBarsPadding().padding(16.dp),
            )
        }
    }
}
