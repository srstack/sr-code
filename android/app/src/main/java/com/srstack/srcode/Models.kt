package com.srstack.srcode

data class ServerConfig(
    val id: String,
    val name: String,
    val url: String,
    var cookie: String = "",
)

data class SessionItem(
    val id: String,
    val title: String,
    val cwd: String,
    val backend: String,
    val status: String,
    val autoApprove: Boolean,
    val unreadAt: String = "",
    val readOnly: Boolean = false,
    val updatedAt: Long = 0L,
    val pending: Boolean = false,
    val model: String = "",
    val delivery: Delivery = Delivery(),
    val lastEventAt: Long = 0L,
    val startedAt: Long = 0L,
    val archived: Boolean = false,
    val subagent: Boolean = false,
    val parentId: String = "",
    val automation: Boolean = false,
    val autoReview: Boolean = false,
) {
    val activeTurn get() = delivery.active
    val activityAt get() = maxOf(updatedAt, lastEventAt, startedAt)
    val review get() = pending || status == "awaiting_permission"
    val running get() = !review && status == "running"
    val unread get() = !review && !running && unreadAt.isNotBlank()
    val stateLabel get() = when {
        review -> "Review"
        running -> "Running"
        unread -> "Unread"
        readOnly -> "Read only"
        status == "live" -> "Ready"
        else -> "Idle"
    }

    fun matches(filter: SessionFilter, query: String): Boolean {
        if (subagent || archived != (filter == SessionFilter.Archived)) return false
        val included = when (filter) {
            SessionFilter.All, SessionFilter.Archived -> true
            SessionFilter.Running -> !automation && running
            SessionFilter.Unread -> !automation && unread
            SessionFilter.Review -> review
        }
        return included && (query.isBlank() || listOf(title, cwd, id, agentDisplayName(backend), model)
            .any { it.contains(query.trim(), ignoreCase = true) })
    }
}

enum class SessionFilter { All, Running, Unread, Review, Archived }

data class Transcript(val turns: List<TurnItem>, val unreadAt: String, val total: Int)

data class RecordedPatch(val path: String, val patch: String, val truncated: Boolean)

data class TurnPart(
    val type: String,
    val content: String,
    val toolName: String,
    val toolCommand: String,
    val toolDetail: String,
    val failed: Boolean = false,
    val patches: List<RecordedPatch> = emptyList(),
)

data class TurnItem(
    val role: String,
    val content: String,
    val parts: List<TurnPart>,
    val time: Long = 0,
    val tokens: Long = 0,
)

data class ModelOption(
    val id: String,
    val label: String,
    val efforts: List<String>,
    val defaultEffort: String,
)

data class ModelCatalog(
    val backends: List<String>,
    val models: Map<String, List<ModelOption>>,
    val defaults: Map<String, String> = emptyMap(),
)

data class PendingInteraction(
    val id: String,
    val sessionId: String,
    val toolName: String,
    val toolInput: String,
    val allowAlways: Boolean,
    val options: List<PermissionOption> = emptyList(),
)

data class PermissionOption(val id: String, val name: String, val kind: String)

fun ModelOption.planner(backend: String): String? =
    if (backend == "agy") Regex("""Orchestrator \((.+)\)""", RegexOption.IGNORE_CASE)
        .matchEntire(label)?.groupValues?.get(1) else null
