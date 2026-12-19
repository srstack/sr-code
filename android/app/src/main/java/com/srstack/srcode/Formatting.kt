package com.srstack.srcode

import java.net.URI

fun normalizeBaseUrl(raw: String): String {
    val value = raw.trim().trimEnd('/')
    require(value.startsWith("http://") || value.startsWith("https://")) {
        "Server URL must start with http:// or https://"
    }
    require(!URI(value).host.isNullOrBlank()) {
        "Server URL must include a host"
    }
    return value
}

fun agentDisplayName(name: String): String = when (name) {
    "agy" -> "Antigravity"
    "claude" -> "Claude Code"
    "codex" -> "Codex"
    "dsh" -> "DeepSeek Harness"
    "kimi" -> "Kimi Code"
    "kiro" -> "Kiro"
    "opencode2" -> "OpenCode"
    "pi" -> "Pi"
    else -> name
}

fun sessionTitle(session: SessionItem): String =
    session.title.ifBlank { session.id.take(12) }

fun cookieFromHeader(header: String): String = header.substringBefore(';').trim()

fun truncated(value: String, limit: Int): String =
    if (value.length <= limit) value else value.take(limit) + "…"
