package com.srstack.srcode

import java.net.URI
import java.time.OffsetDateTime

fun normalizeBaseUrl(raw: String): String {
    val value = raw.trim().trimEnd('/')
    val uri = runCatching { URI(value) }.getOrNull()
    require(uri != null && uri.scheme in setOf("http", "https") && !uri.host.isNullOrBlank()) {
        "Enter a valid HTTP or HTTPS server URL"
    }
    require(uri.rawUserInfo == null && uri.rawQuery == null && uri.rawFragment == null &&
        (uri.port == -1 || uri.port in 1..65535)) { "Enter a server URL without credentials, query or fragment" }
    return value
}

fun agentDisplayName(name: String): String = when (name) {
    "agy" -> "Antigravity"
    "claude" -> "Claude Code"
    "codex" -> "Codex"
    "dsh" -> "DeepSeek Harness"
    "kimi" -> "Kimi Code"
    "kiro", "kiro-legacy" -> "Kiro"
    "opencode", "opencode2" -> "OpenCode"
    "pi" -> "Pi"
    else -> name.ifBlank { "Assistant" }
}

fun sessionTitle(session: SessionItem): String {
    val (text, files) = splitUploads(session.title)
    return text.ifBlank { files.firstOrNull()?.name ?: session.id.take(12) }
}

fun cookieFromHeader(header: String): String = header.substringBefore(';').trim()

fun truncated(value: String, limit: Int): String =
    if (value.length <= limit) value else value.take(limit) + "…"

fun timestamp(raw: String): Long {
    if (raw.isEmpty()) return 0
    return runCatching { OffsetDateTime.parse(raw).toInstant().toEpochMilli().coerceAtLeast(0) }.getOrDefault(0L)
}

data class Upload(val batch: String, val name: String) {
    val image get() = name.substringAfterLast('.', "").lowercase() in setOf("jpg", "jpeg", "png", "webp", "gif")
}

private val uploadLine = Regex("""^\[file: /(?:[^\r\n]*?/)?attachments/([^/\r\n]+)/([^/\r\n]+?)\](?: (.*))?$""")

fun splitUploads(source: String): Pair<String, List<Upload>> {
    if ("[file: /" !in source) return source to emptyList()
    val files = mutableListOf<Upload>()
    val text = source.lines().mapNotNull { line ->
        val match = uploadLine.matchEntire(line) ?: return@mapNotNull line
        files.add(Upload(match.groupValues[1], match.groupValues[2]))
        match.groups[3]?.value
    }
    return text.joinToString("\n") to files
}
