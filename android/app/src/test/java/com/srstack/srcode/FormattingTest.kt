package com.srstack.srcode

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class FormattingTest {
    @Test
    fun normalizesServerUrl() {
        assertEquals("https://example.com", normalizeBaseUrl(" https://example.com/// "))
    }

    @Test
    fun rejectsUnsupportedServerUrl() {
        assertThrows(IllegalArgumentException::class.java) {
            normalizeBaseUrl("example.com")
        }
        assertThrows(IllegalArgumentException::class.java) {
            normalizeBaseUrl("https://")
        }
    }

    @Test
    fun usesFullAgentNames() {
        assertEquals("Claude Code", agentDisplayName("claude"))
        assertEquals("DeepSeek Harness", agentDisplayName("dsh"))
        assertEquals("Kimi Code", agentDisplayName("kimi"))
        assertEquals("OpenCode", agentDisplayName("opencode2"))
    }

    @Test
    fun parsesSessionCookie() {
        assertEquals("session=abc123", cookieFromHeader("session=abc123; Path=/; HttpOnly"))
    }

    @Test
    fun truncatesLongValues() {
        assertEquals("ab…", truncated("abcdef", 2))
        assertEquals("abc", truncated("abc", 4))
    }
}
