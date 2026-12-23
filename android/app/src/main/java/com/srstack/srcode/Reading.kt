package com.srstack.srcode

private val spaces = Regex("\\s+")

internal fun TurnItem.searchText(): String {
    if (role != "user" && role != "assistant") return ""
    val body = (listOf(content) + parts.filter { it.type == "text" && !it.isActivity }.map { it.content })
        .joinToString("\n")
    val visible = if (role == "user") splitUploads(body.trim()).first else body
    return visible.replace(spaces, " ").trim()
}

internal fun searchExcerpt(text: String, query: String): String? {
    val term = query.trim().replace(spaces, " ")
    val at = text.indexOf(term, ignoreCase = true)
    if (at < 0 || text.isBlank()) return null
    val start = (at - 30).coerceAtLeast(0)
    val end = (at + term.length + 65).coerceAtMost(text.length)
    return (if (start > 0) "…" else "") + text.substring(start, end) + if (end < text.length) "…" else ""
}

internal fun quotedDraft(text: String, draft: CharSequence): String {
    val gap = when {
        draft.isEmpty() || draft.endsWith("\n\n") -> ""
        draft.endsWith('\n') -> "\n"
        else -> "\n\n"
    }
    return gap + text.lineSequence().joinToString("\n") { "> $it" } + "\n\n"
}

internal fun TurnItem.reviewPatches(live: Boolean) = parts.filter {
    it.type == "tool" && !it.failed && (!live || it.content.isNotBlank())
}.flatMap { it.patches }

internal data class PatchRow(val path: String, val text: String, val ref: String = "", val heading: Boolean = false)

private val hunkHeader = Regex("""^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@""")

internal fun RecordedPatch.rows(): List<PatchRow> = buildList {
    add(PatchRow(path, path + if (truncated) " · Partial patch" else "", heading = true))
    var before: Int? = null
    var after: Int? = null
    for (line in patch.lineSequence()) {
        val ref = when {
            line.startsWith("@@") -> {
                val hunk = hunkHeader.find(line)
                before = hunk?.groupValues?.get(1)?.toIntOrNull()
                after = hunk?.groupValues?.get(2)?.toIntOrNull()
                ""
            }
            before == null && (line.startsWith("--- ") || line.startsWith("+++ ")) -> ""
            line.startsWith('-') -> before?.let { before = it + 1; "old line $it" } ?: "removed"
            line.startsWith('+') -> after?.let { after = it + 1; "new line $it" } ?: "added"
            else -> {
                if (line.startsWith(' ')) {
                    before = before?.plus(1)
                    after = after?.plus(1)
                }
                ""
            }
        }
        if (line.isNotEmpty()) add(PatchRow(path, line, ref))
    }
}

internal fun reviewQuote(rows: List<PatchRow>): String = rows.filter { it.ref.isNotEmpty() }
    .groupBy { it.path }.entries.joinToString("\n\n") { (path, changes) ->
        "$path (recorded patch)\n" + changes.joinToString("\n") { it.ref + "  " + it.text }
    }
