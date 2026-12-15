package dev.getorbyte.orbyte

import kotlinx.serialization.Serializable
import java.time.Duration
import java.time.Instant
import java.time.OffsetDateTime

// What the computer sends: internal/daemon/phone.go. Unknown fields are
// ignored and missing ones take the defaults, so a newer Orbyte on the
// computer does not break this app.

@Serializable
data class PullRequest(
    val number: Int = 0,
    val title: String = "",
    val url: String = "",
    val provider: String = "",
    val ci: String = "none", // none | pending | passing | failing
) {
    val kind get() = if (provider == "gitlab") "MR" else "PR"
    val ref get() = if (provider == "gitlab") "!$number" else "#$number"
}

@Serializable
data class PlanTask(
    val id: String = "",
    val role: String = "",
    val title: String = "",
    val prompt: String = "",
    val dependsOn: List<String> = emptyList(),
    val status: String = "pending", // pending | running | done | failed
    val session: String? = null,
    val note: String? = null,
)

@Serializable
data class Plan(
    val key: String = "",
    val summary: String = "",
    val status: String = "", // drafting | proposed | approved | done | failed | rejected
    val repo: String = "",
    val tasks: List<PlanTask> = emptyList(),
)

@Serializable
data class SignOffFile(val path: String = "", val added: Int = 0, val deleted: Int = 0, val binary: Boolean = false)

@Serializable
data class SignOffInfo(
    val head: String = "",
    val summary: String? = null,
    val commits: List<String> = emptyList(),
    val more: Int = 0,
    val files: List<SignOffFile> = emptyList(),
    val added: Int = 0,
    val deleted: Int = 0,
    val dirty: Boolean = false,
    val at: String? = null,
) {
    val line: String
        get() {
            val n = commits.size + more
            val f = files.size
            return "$n commit${if (n == 1) "" else "s"} · $f file${if (f == 1) "" else "s"} · +$added −$deleted"
        }
}

/** One thing waiting on you. */
@Serializable
data class NeedItem(
    val kind: String = "", // permission | question | choice | plan | merge | signoff | exited
    val id: String? = null,
    val name: String? = null,
    val role: String? = null,
    val mission: String? = null,
    val text: String = "",
    val at: String? = null,
    val pr: PullRequest? = null,
    val plan: Plan? = null,
    val options: List<String> = emptyList(),
    val signOff: SignOffInfo? = null,
    val inPlan: String? = null,
    val checks: List<String> = emptyList(),
) {
    /** Stable across refreshes, so a notification is sent once. */
    val key get() = kind + ":" + (id ?: plan?.key ?: mission ?: text)
}

@Serializable
data class Agent(
    val id: String = "",
    val name: String = "",
    val role: String = "",
    val mission: String? = null,
    val repo: String? = null,
    val status: String = "",
    val needs: Boolean = false,
    val pr: PullRequest? = null,
)

@Serializable
data class CrewState(
    val needs: List<NeedItem> = emptyList(),
    val crew: List<Agent> = emptyList(),
    val host: String? = null,
)

@Serializable
data class PRItem(
    val number: Int = 0,
    val title: String = "",
    val url: String = "",
    val provider: String = "",
    val state: String = "open", // open | merged | closed
    val ci: String = "none",
    val draft: Boolean = false,
    val conflict: Boolean = false,
    val repo: String = "",
    val branch: String? = null,
    val mission: String? = null,
    val agent: String = "",
    val agentId: String = "",
    val role: String = "",
    val live: Boolean = false,
    val at: String? = null,
) {
    enum class Stage(val title: String) {
        Ready("Ready to merge"), Fixing("Needs fixing"), Progress("In review"), Merged("Merged"), Closed("Closed")
    }

    val stage: Stage
        get() = when {
            state == "merged" -> Stage.Merged
            state == "closed" -> Stage.Closed
            conflict || ci == "failing" -> Stage.Fixing
            draft || ci == "pending" -> Stage.Progress
            else -> Stage.Ready
        }
    val kind get() = if (provider == "gitlab") "MR" else "PR"
    val ref get() = if (provider == "gitlab") "!$number" else "#$number"
}

@Serializable
data class PRList(val prs: List<PRItem> = emptyList())

@Serializable
data class ChatItem(
    val kind: String = "", // user | assistant | tool | note
    val text: String? = null,
    val tool: String? = null,
    val input: String? = null,
    val result: String? = null,
    val error: Boolean = false,
    val done: Boolean = false,
    val at: String? = null,
    val from: String? = null,
    val updates: List<String> = emptyList(),
)

/** A menu the agent shows before it runs (folder trust, MCP servers). */
@Serializable
data class Asking(val question: String = "", val options: List<String> = emptyList())

@Serializable
data class Mission(
    val agent: Agent = Agent(),
    val title: String? = null,
    val attention: String? = null,
    val activity: String? = null,
    val asking: Asking? = null,
    val signOff: SignOffInfo? = null,
    val inPlan: String? = null,
    val checks: List<String> = emptyList(),
    val chat: List<ChatItem> = emptyList(),
    /** Where [chat] starts in the whole conversation (it is the tail). */
    val chatStart: Int = 0,
)

object Roles {
    fun label(role: String?): String = when (role) {
        "dev" -> "Dev"
        "qa" -> "QA"
        "review" -> "Review"
        "core" -> "Core"
        null, "" -> ""
        else -> role.replaceFirstChar { it.uppercase() }
    }
}

object Status {
    fun label(status: String): String = when (status) {
        "starting" -> "Starting"
        "working" -> "Working"
        "needs_input" -> "Needs you"
        "idle" -> "Idle"
        "exited" -> "Stopped"
        "done" -> "Done"
        "pr_open" -> "PR open"
        "ci_pending" -> "CI running"
        "ci_failed" -> "CI failed"
        "pr_ready" -> "Ready to merge"
        "merged" -> "Merged"
        "merge_conflict" -> "Merge conflict"
        "sign_off" -> "Needs your sign-off"
        else -> status.replace('_', ' ').replaceFirstChar { it.uppercase() }
    }
}

/** "2m ago", "3h ago", "Mon"; empty for Go's zero time or an unparsable one. */
fun ago(at: String?, now: Instant = Instant.now()): String {
    if (at.isNullOrBlank()) return ""
    val t = runCatching { OffsetDateTime.parse(at).toInstant() }.getOrNull() ?: return ""
    if (t.epochSecond < 0) return ""
    val d = Duration.between(t, now)
    return when {
        d.seconds < 60 -> "now"
        d.toMinutes() < 60 -> "${d.toMinutes()}m ago"
        d.toHours() < 24 -> "${d.toHours()}h ago"
        else -> "${d.toDays()}d ago"
    }
}
