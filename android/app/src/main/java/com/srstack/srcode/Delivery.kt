package com.srstack.srcode

data class PendingMessage(val id: String, val text: String, val model: String = "", val unconfirmed: Boolean = false, val managed: Boolean = false)

data class Delivery(
    val active: String = "",
    val prompt: String = "",
    val items: List<PendingMessage> = emptyList(),
    val paused: Boolean = false,
    val stopping: Boolean = false,
    val canSteer: Boolean = false,
    val activity: TurnActivity? = null,
) {
    // Activity and backlog are independent. A queue without an owner
    // requires an explicit resume, even if a stale status says "idle".
    val blocked get() = stopping || (items.isNotEmpty() && (paused || active.isEmpty()))
    val resumable get() = items.isNotEmpty() && active.isEmpty() && !stopping
    fun sameQueue(other: Delivery) = active == other.active && items == other.items &&
        paused == other.paused && stopping == other.stopping && prompt == other.prompt

    val caption get() = when {
        stopping -> "Stopping…"
        blocked -> "Queue paused · " + items.size
        items.isNotEmpty() -> "Queued · " + items.size
        else -> "In progress"
    }

    fun preview(transcript: Transcript): String? {
        if (items.isNotEmpty()) return items.first().displayText()
        if (active.isEmpty() || prompt.isBlank()) return null
        val last = transcript.turns.lastOrNull { it.role == "user" }
        if (last?.content?.trim() == prompt.trim()) return null
        return messageText(prompt)
    }
}

sealed class SendResult(val state: Delivery) {
    class Accepted(state: Delivery, val queued: Boolean) : SendResult(state)
    class Blocked(state: Delivery) : SendResult(state)
}

internal fun messageText(prompt: String): String {
    val (text, files) = splitUploads(prompt)
    return (listOf(text.trim()) + files.map { "📎 " + it.name }).filter { it.isNotBlank() }.joinToString("\n")
}

internal fun PendingMessage.displayText() = messageText(text)

data class TurnActivity(
    val phase: String,
    val message: String,
    val updated: Long,
    val until: Long = 0,
    val count: Int = 0,
) {
    fun label(now: Long): String {
        val age = if (updated > 0) (now - updated) / 1000 else 0
        fun duration(seconds: Long): String {
            val rest = seconds % 60
            if (seconds < 60) return "${seconds}s"
            return "${seconds / 60}m" + if (rest == 0L) "" else " ${rest}s"
        }
        if (phase == "scheduled" && until > now) {
            return "Scheduled · " + duration((until - now + 999) / 1000) + if (count > 1) " · +${count - 1}" else ""
        }
        val quiet = if (phase == "scheduled" && until > 0) (now - until) / 1000 else age
        if (quiet >= 90) return "No new activity for " + duration(quiet / 30 * 30)
        return when (phase) {
            "scheduled" -> "Waiting for timer"
            "background" -> "Waiting for $count background " + if (count == 1) "task" else "tasks"
            "running" -> if (count > 1) "Running $count tools" else if (message.isBlank()) "Running" else "Running · $message"
            "mcp" -> "MCP · " + message.ifBlank { "In progress" }
            "thinking" -> "Thinking"
            "warning" -> "Warning · $message"
            "retrying" -> "Retrying"
            "compacting" -> "Compacting context"
            "responding" -> if (age < 12) "Responding" else "Waiting for agent"
            else -> "Waiting for agent"
        }
    }
}

enum class QueueAction { Resume, Remove, Next, Edit, Insert }

fun Delivery.actionsFor(item: PendingMessage): List<QueueAction> = buildList {
    if (!item.managed && !item.unconfirmed && !stopping) {
        if (canSteer && active.isNotBlank()) add(QueueAction.Insert)
        if (items.firstOrNull()?.unconfirmed == false && items.first().id != item.id) add(QueueAction.Next)
        add(QueueAction.Edit)
    }
    add(QueueAction.Remove)
}
