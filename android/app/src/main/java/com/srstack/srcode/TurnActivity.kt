package com.srstack.srcode

internal val TurnPart.isActivity: Boolean
    get() = type == "tool" || type == "thinking" || toolName.isNotBlank()

internal data class ActivitySummary(val label: String, val failed: Int)

// Match the categories in internal/web/static/conversation.js. Unrecognized
// tools still count, and failures are a subset of calls, never extra calls.
internal fun TurnItem.activitySummary(): ActivitySummary? {
    val counts = mutableMapOf<String, Int>()
    var failed = 0
    var thinking = false
    for (part in parts) {
        if (!part.isActivity) continue
        if (part.type == "thinking") {
            thinking = true
            continue
        }
        if (part.failed) failed++
        val kind = when (part.toolName.lowercase().replace("_", "").replace("-", "")) {
            "read", "readfile", "viewfile", "fsread" -> "read"
            "edit", "multiedit", "write", "editfile", "writefile", "replaceinfile", "applypatch",
            "strreplacefile", "strreplace", "strreplaceeditor", "fswrite", "replacefilecontent",
            "multireplacefilecontent", "writetofile" -> "edit"
            "glob", "grep", "search", "grepsearch", "searchfiles", "find", "findbyname", "websearch", "searchweb" -> "search"
            "webfetch", "fetchurl", "readurlcontent", "fetch" -> "web fetch"
            "task", "tasklist", "taskoutput", "taskcreate", "taskget", "taskstop", "taskupdate",
            "todolist", "todowrite", "updateplan" -> "task operation"
            "shell", "bash", "localshell", "exec", "execcommand", "execute", "runcommand", "executebash" -> "command"
            else -> "tool call"
        }
        counts[kind] = counts.getOrDefault(kind, 0) + 1
    }
    if (counts.isEmpty()) return if (thinking) ActivitySummary("Reasoning", 0) else null
    val kinds = listOf("read", "edit", "search", "web fetch", "task operation", "command", "tool call")
    val label = kinds.mapNotNull { kind ->
        val count = counts[kind] ?: return@mapNotNull null
        val suffix = if (count == 1) "" else if (kind.endsWith("ch")) "es" else "s"
        "$count $kind$suffix"
    }.joinToString(" · ")
    return ActivitySummary(label, failed)
}
