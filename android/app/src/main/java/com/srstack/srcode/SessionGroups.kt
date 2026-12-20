package com.srstack.srcode

internal sealed interface SessionRow {
    data class Header(val cwd: String, val label: String, val count: Int, val collapsed: Boolean, val pinned: Boolean = false) : SessionRow
    data class Chat(val session: SessionItem) : SessionRow
}

// The server's full cwd identifies a workspace. Like the web sidebar, only
// show as many trailing path components as needed to distinguish names.
internal fun workspaceLabels(paths: Set<String>): Map<String, String> {
    val suffixes = paths.associateWith { path ->
        val parts = path.split('/', '\\').filter { it.isNotEmpty() }
        parts.indices.reversed().map { parts.subList(it, parts.size).joinToString("/") }
    }
    val counts = suffixes.values.flatten().groupingBy { it }.eachCount()
    return suffixes.mapValues { (path, names) ->
        names.firstOrNull { counts[it] == 1 } ?: path.ifBlank { "Unknown workspace" }
    }
}

internal fun togglePin(pins: List<String>, cwd: String): List<String> =
    if (cwd in pins) pins - cwd else listOf(cwd) + pins

// Only reorder groups. A new agent event counts as activity even if the
// latest user input in that workspace was earlier.
internal fun sessionRows(
    sessions: List<SessionItem>,
    labels: Map<String, String>,
    filter: SessionFilter,
    query: String,
    collapsed: Set<String>,
    pins: List<String> = emptyList(),
): List<SessionRow> = buildList {
    val ranks = pins.withIndex().associate { it.value to it.index }
    val groups = sessions.groupBy { it.cwd }
    val activity = groups.mapValues { (_, rows) -> rows.maxOf { maxOf(it.updatedAt, it.lastEventAt) } }
    val sorted = groups.keys.sortedWith(compareBy<String> { ranks[it] ?: Int.MAX_VALUE }
        .thenByDescending { activity.getValue(it) })
    for (cwd in sorted) {
        val items = groups.getValue(cwd).filter { it.matches(filter, query) }
        if (items.isEmpty()) continue
        add(SessionRow.Header(cwd, labels.getValue(cwd), items.size, cwd in collapsed, cwd in ranks))
        if (cwd !in collapsed) items.forEach { add(SessionRow.Chat(it)) }
    }
}
