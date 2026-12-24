package com.srstack.srcode

data class PendingMessage(val id: String, val text: String, val model: String = "", val unconfirmed: Boolean = false)

data class Delivery(
    val active: String = "",
    val prompt: String = "",
    val items: List<PendingMessage> = emptyList(),
    val paused: Boolean = false,
    val stopping: Boolean = false,
) {
    // Activity and backlog are independent. A queue without an owner
    // requires an explicit resume, even if a stale status says "idle".
    val blocked get() = stopping || (items.isNotEmpty() && (paused || active.isEmpty()))
    val resumable get() = items.isNotEmpty() && active.isEmpty() && !stopping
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
