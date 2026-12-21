package com.srstack.srcode

internal sealed interface SessionRow {
    data class Header(val cwd: String, val label: String, val count: Int, val collapsed: Boolean, val pinned: Boolean = false, val automation: Boolean = false) : SessionRow
    data class Chat(
        val session: SessionItem, val depth: Int = 0,
        val childCount: Int = 0, val expanded: Boolean = false,
        val runCount: Int = 0, val runsExpanded: Boolean = false,
    ) : SessionRow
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

internal val recentSessions = compareByDescending<SessionItem> { it.activityAt }.thenBy { it.id }

internal fun sessionRows(
    sessions: List<SessionItem>,
    labels: Map<String, String>,
    filter: SessionFilter,
    query: String,
    collapsed: Set<String>,
    pins: List<String> = emptyList(),
    expanded: Set<String> = emptySet(),
    expandedRuns: Set<String> = emptySet(),
    automationsExpanded: Boolean = query.isNotBlank() || filter != SessionFilter.All,
): List<SessionRow> = buildList {
    val ranks = pins.withIndex().associate { it.value to it.index }
    // Resolve ownership before grouping by workspace. The child may run in
    // another checkout, and only its own transcript knows its real cwd.
    val children = sessions.filter { it.subagent && it.parentId.isNotBlank() }
        .groupBy { it.backend to it.parentId }
    val visited = mutableSetOf<String>()
    val roots = sessions.filter { !it.subagent && it.archived == (filter == SessionFilter.Archived) }
    // In search and Review, show matching runs directly even if their owner
    // does not match the filter. In the inbox, nest only under a visible root.
    val owners = if (query.isBlank() && (filter == SessionFilter.All || filter == SessionFilter.Archived)) {
        roots.filterNot { it.automation }.mapTo(hashSetOf()) { it.backend to it.id }
    } else emptySet()
    val (attached, independent) = roots.partition { it.automation && (it.backend to it.parentId) in owners }
    val runs = attached.groupBy { it.backend to it.parentId }
    val groups = independent.groupBy { if (it.automation) null else it.cwd }
    val activity = groups.mapValues { (_, rows) -> rows.maxOf { it.activityAt } }
    val sorted = groups.keys.sortedWith(compareBy<String?> { it == null }
        .thenBy { ranks[it] ?: Int.MAX_VALUE }
        .thenByDescending { activity.getValue(it) })
    for (cwd in sorted) {
        val items = groups.getValue(cwd).filter { it.matches(filter, query) }
        if (items.isEmpty()) continue
        val header = if (cwd == null) {
            SessionRow.Header("", "Automations", items.size, !automationsExpanded, automation = true)
        } else {
            SessionRow.Header(cwd, labels.getValue(cwd), items.size, cwd in collapsed, cwd in ranks)
        }
        add(header)
        if (header.collapsed) continue
        // Only traverse from a root. Orphans and cycles cannot open new workspaces.
        val stack = ArrayDeque<Pair<SessionItem, Int>>()
        for (root in items.sortedWith(recentSessions)) {
            stack.addLast(root to 0)
            while (stack.isNotEmpty()) {
                val (item, depth) = stack.removeLast()
                if (!visited.add(item.id)) continue
                val subs = children[item.backend to item.id].orEmpty()
                val open = subs.isNotEmpty() && item.id in expanded
                val jobs = runs[item.backend to item.id].orEmpty()
                val showRuns = jobs.isNotEmpty() && item.id in expandedRuns
                add(SessionRow.Chat(item, depth, subs.size, open, jobs.size, showRuns))
                if (open) subs.sortedWith(recentSessions).asReversed().forEach { stack.addLast(it to depth + 1) }
                if (showRuns) jobs.sortedWith(recentSessions).asReversed().forEach { stack.addLast(it to depth + 1) }
            }
        }
    }
}
